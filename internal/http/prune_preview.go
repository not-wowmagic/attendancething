package http

import (
	stdhttp "net/http"

	"attendancething/internal/repo"
)

// Prune preview (PR-10): GET /admin/maintenance/prune-preview (super_admin)
// shows how many rows the Python prune script would delete/scrub right now
// (scripts/prune_sessions.py): failed_attempts older than the retention
// window are deleted, attendance-device sessions older than the window
// have their IP/user-agent scrubbed, and expired login sessions are
// deleted. Display only — the actual prune is the CLI in PR-13. Backups
// are never pruned by that script, so they are not counted here.

type prunePreviewPageData struct {
	User                 repo.AdminUser
	CSRF                 string
	Active               string
	RetentionDays        int
	CutoffText           string
	FailedAttempts       int
	SessionsToScrub      int
	ExpiredLoginSessions int
}

func (s *Server) prunePreviewPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	now := s.now()
	pv, err := s.store.PrunePreviewCounts(r.Context(), now, s.cfg.SessionRetentionDays)
	if err != nil {
		s.logger.Error("prune preview", "error", err)
		s.internalError(w)
		return
	}
	s.renderAdmin(w, s.adminTemplate(adminPrunePreviewPage), prunePreviewPageData{
		User: user, CSRF: rawCSRF(r), Active: "backups",
		RetentionDays:        s.cfg.SessionRetentionDays,
		CutoffText:           localTimeText(pv.Cutoff, s.locationOrUTC()),
		FailedAttempts:       pv.FailedAttempts,
		SessionsToScrub:      pv.SessionsToScrub,
		ExpiredLoginSessions: pv.ExpiredLoginSessions,
	})
}
