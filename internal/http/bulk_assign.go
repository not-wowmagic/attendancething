package http

import (
	stdhttp "net/http"
	"strconv"
	"strings"

	"attendancething/internal/repo"
)

// Bulk assign (PR-10): GET /admin/events/{id}/bulk-assign renders exact-match
// criteria selects (program / year level / section sourced from distinct
// ACTIVE student values) plus an explicit whole-roster tick. POST to the
// same path is the preview step (no mutation); POST …/bulk-assign/apply
// commits in one transaction with the audit. Safe default (§9): at least
// one criterion OR the whole-roster checkbox is required — an empty submit
// is a 400, never an implicit assign-everyone.

const msgBulkCriteriaRequired = "Pick at least one criterion or tick whole active roster."

type bulkAssignPageData struct {
	User      repo.AdminUser
	CSRF      string
	Active    string
	EventID   int64
	EventName string
	Programs  []string
	Years     []string
	Sections  []string
	Selected  repo.BulkCriteria
	Error     string
	Preview   *repo.BulkPreview
}

func bulkCriteriaFromForm(r *stdhttp.Request) repo.BulkCriteria {
	return repo.BulkCriteria{
		Program:     strings.TrimSpace(r.PostFormValue("program")),
		YearLevel:   strings.TrimSpace(r.PostFormValue("year_level")),
		Section:     strings.TrimSpace(r.PostFormValue("section")),
		WholeRoster: r.PostFormValue("whole_roster") == "true",
	}
}

// bulkAssignAuditMeta is the ordered audit metadata for a bulk apply:
// criteria map first, then the added/skipped counts (never any secret).
type bulkAssignAuditMeta struct {
	Criteria struct {
		Program     string `json:"program,omitempty"`
		YearLevel   string `json:"year_level,omitempty"`
		Section     string `json:"section,omitempty"`
		WholeRoster bool   `json:"whole_roster,omitempty"`
	} `json:"criteria"`
	Added   int64 `json:"added"`
	Skipped int64 `json:"skipped"`
}

func (s *Server) loadBulkAssignPage(w stdhttp.ResponseWriter, r *stdhttp.Request, ev repo.Event, selected repo.BulkCriteria, errMsg string, preview *repo.BulkPreview, status int) {
	programs, years, sections, err := s.store.DistinctBulkOptions(r.Context())
	if err != nil {
		s.logger.Error("bulk assign options", "error", err)
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	s.renderAdminStatus(w, s.adminTemplate(adminBulkAssignPage), bulkAssignPageData{
		User: user, CSRF: rawCSRF(r), Active: "events",
		EventID: ev.ID, EventName: ev.Name,
		Programs: programs, Years: years, Sections: sections,
		Selected: selected, Error: errMsg, Preview: preview,
	}, status)
}

// bulkAssignPageGET is GET /admin/events/{id}/bulk-assign (event_admin+).
func (s *Server) bulkAssignPageGET(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	ev, ok := s.eventByPathID(w, r, "bulk assign page")
	if !ok {
		return
	}
	s.loadBulkAssignPage(w, r, ev, repo.BulkCriteria{}, "", nil, stdhttp.StatusOK)
}

// bulkAssignPreview is POST /admin/events/{id}/bulk-assign: counts only,
// no mutation (event_admin+, CSRF-checked).
func (s *Server) bulkAssignPreview(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	_, id, ok := s.beginEventAction(w, r)
	if !ok {
		return
	}
	ev, err := s.store.GetEventByID(r.Context(), id)
	if err != nil {
		s.eventError(w, "bulk assign preview", err)
		return
	}
	criteria := bulkCriteriaFromForm(r)
	if !criteria.Valid() {
		s.loadBulkAssignPage(w, r, ev, criteria, msgBulkCriteriaRequired, nil, stdhttp.StatusBadRequest)
		return
	}
	preview, err := s.store.BulkPreviewCounts(r.Context(), id, criteria)
	if err != nil {
		s.logger.Error("bulk assign preview", "error", err)
		s.internalError(w)
		return
	}
	s.loadBulkAssignPage(w, r, ev, criteria, "", &preview, stdhttp.StatusOK)
}

// bulkAssignApply is POST /admin/events/{id}/bulk-assign/apply: one
// transaction enrolls matched active students (idempotent) and appends the
// audited counts + criteria. Redirects to the event detail (303).
func (s *Server) bulkAssignApply(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, id, ok := s.beginEventAction(w, r)
	if !ok {
		return
	}
	ev, err := s.store.GetEventByID(r.Context(), id)
	if err != nil {
		s.eventError(w, "bulk assign apply", err)
		return
	}
	criteria := bulkCriteriaFromForm(r)
	if !criteria.Valid() {
		s.loadBulkAssignPage(w, r, ev, criteria, msgBulkCriteriaRequired, nil, stdhttp.StatusBadRequest)
		return
	}
	now := s.now()
	err = s.store.Tx(r.Context(), func(tx *repo.Store) error {
		added, skipped, err := tx.ApplyBulkAssign(r.Context(), id, criteria)
		if err != nil {
			return err
		}
		var meta bulkAssignAuditMeta
		meta.Criteria.Program = criteria.Program
		meta.Criteria.YearLevel = criteria.YearLevel
		meta.Criteria.Section = criteria.Section
		meta.Criteria.WholeRoster = criteria.WholeRoster
		meta.Added = added
		meta.Skipped = skipped
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, EventID: &id,
			Action: "event_participants_bulk_assigned", Result: "success",
			MetadataJSON: metadataAny(meta),
		})
		return err
	})
	if err != nil {
		s.logger.Error("bulk assign apply", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/events/"+strconv.FormatInt(id, 10), stdhttp.StatusSeeOther)
}
