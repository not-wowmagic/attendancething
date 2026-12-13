// Student CSV import (spec items 59-61, 66): Python's header contract and
// per-row PIN rule, with the spec's per-row error report replacing Python's
// abort-everything 400. Valid rows commit together in ONE transaction;
// rejected rows are reported with a row number and a reason and are never
// partially applied.
package http

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"io"
	stdhttp "net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

const (
	// maxImportCSVBytes is the final documented upload cap (PR-14 item 121):
	// MaxImportBodyBytes, the same 2 MiB the bodyLimit middleware enforces
	// on this route before the handler runs.
	maxImportCSVBytes = MaxImportBodyBytes

	msgImportTooLarge = "The CSV file is larger than the 2 MB import limit."
	msgImportUpload   = "Upload a CSV file in the roster field."
	msgImportEncoding = "The CSV file must be UTF-8 encoded."
)

// importColumns is Python's required set (app/main.py:326). Header order is
// free, extra columns are tolerated and middle_name is optional, exactly as
// DictReader behaved. Sorted for Python's error copy.
var importColumns = []string{
	"student_number", "first_name", "last_name", "program", "year_level", "section", "pin",
}

var msgImportHeader = "CSV requires columns: " + strings.Join(sortedCopy(importColumns), ", ")

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

// importRow is one parsed CSV data row (line 2 = first data row).
type importRow struct {
	Line   int
	Values map[string]string
	Raw    []string
	Reason string // structural rejection found while parsing
}

// importOutcome is the per-row result of the apply pass.
type importOutcome struct {
	Created  int
	Updated  int
	Skipped  int
	Rejected []importRow
}

// importErrorRow is one rejected row shown/downloaded to the admin. PIN is
// never echoed: the download redacts the pin column and the HTML shows only
// the row number, student number and reason.
type importErrorRow struct {
	Line   int
	Number string
	Reason string
	Raw    []string
}

// importResultData is the import result/refresh page.
type importResultData struct {
	User      repo.AdminUser
	CSRF      string
	Active    string
	Created   int
	Updated   int
	Skipped   int
	Rejected  int
	Errors    []importErrorRow
	ReportURL string
}

// parseStudentCSV validates the header and splits rows. It returns the
// header, the data rows (with structural row errors attached) and a 400
// message when the upload as a whole is unusable (Python's header error or a
// non-UTF-8 file).
func parseStudentCSV(data []byte) (header []string, rows []importRow, msg string) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}) // utf-8-sig
	if !utf8.Valid(data) {
		return nil, nil, msgImportEncoding
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1 // structural errors are per row, not fatal
	records, err := reader.ReadAll()
	if err != nil || len(records) == 0 {
		return nil, nil, msgImportHeader
	}
	header = records[0]
	present := map[string]bool{}
	for _, name := range header {
		present[name] = true
	}
	for _, required := range importColumns {
		if !present[required] {
			return nil, nil, msgImportHeader
		}
	}
	for i, record := range records[1:] {
		row := importRow{Line: i + 2, Raw: record}
		if len(record) != len(header) {
			row.Reason = "Row has the wrong number of fields."
			rows = append(rows, row)
			continue
		}
		row.Values = make(map[string]string, len(header))
		for j, name := range header {
			row.Values[name] = record[j]
		}
		rows = append(rows, row)
	}
	return header, rows, ""
}

// importOptions carries the POSTed conflict choices plus the audit context.
type importOptions struct {
	UpdateExisting bool
	UpdatePIN      bool
	Now            time.Time
	Audit          repo.AuditLog // admin/action/ip; timestamp and metadata set here
}

// applyStudentImport validates and applies rows inside ONE transaction
// together with the audit row (accepted rows never commit partially).
// Conflict policy (spec item 60; Python has no update path):
//   - default: an existing student_number is skipped (Python's `continue`),
//     before any PIN validation, so a bad PIN on a skipped row is not an
//     error (Python parity);
//   - updateExisting: name/program/year/section are rewritten, status is
//     left alone, the stored PIN stays;
//   - updatePIN: the CSV PIN replaces the hash, independently of
//     updateExisting (names stay), but only when it is exactly six digits.
func applyStudentImport(ctx context.Context, store *repo.Store, rows []importRow, opts importOptions) (importOutcome, error) {
	out := importOutcome{}
	err := store.Tx(ctx, func(tx *repo.Store) error {
		for _, row := range rows {
			if row.Reason != "" {
				out.Rejected = append(out.Rejected, row)
				continue
			}
			values := trimmedValues(row)
			number := values["student_number"]
			if number == "" {
				out.Rejected = append(out.Rejected, reject(row, "Student number is required."))
				continue
			}
			existing, err := tx.GetStudentByNumber(ctx, number)
			isNew := errors.Is(err, sql.ErrNoRows)
			if err != nil && !isNew {
				return err
			}
			if !isNew && !opts.UpdateExisting && !opts.UpdatePIN {
				out.Skipped++
				continue
			}
			// PIN replacement is its own opt-in: it works without
			// update_existing and validates exactly six digits on every row
			// whose PIN would change (all new rows, existing only when asked).
			needsPINHash := isNew || opts.UpdatePIN
			if isNew || opts.UpdateExisting {
				if reason := missingRequired(values); reason != "" {
					out.Rejected = append(out.Rejected, reject(row, reason))
					continue
				}
			}
			var hash string
			if needsPINHash {
				if !pinPattern.MatchString(values["pin"]) {
					out.Rejected = append(out.Rejected, reject(row, "PIN must be exactly 6 digits."))
					continue
				}
				hash, err = auth.HashPassword(values["pin"])
				if err != nil {
					return err
				}
			}
			if isNew {
				student := repo.Student{
					StudentNumber: number, AttendancePINHash: hash, Status: "active",
					CreatedAt: opts.Now, UpdatedAt: opts.Now,
				}
				applyImportValues(&student, values)
				if _, err := tx.CreateStudent(ctx, student); err != nil {
					return err
				}
				out.Created++
				continue
			}
			if opts.UpdateExisting {
				applyImportValues(&existing, values)
			}
			if opts.UpdatePIN {
				existing.AttendancePINHash = hash
			}
			if err := tx.UpdateStudent(ctx, existing); err != nil {
				return err
			}
			out.Updated++
		}
		audit := opts.Audit
		audit.Timestamp = opts.Now
		audit.MetadataJSON = metadataAny(map[string]int{
			"created": out.Created, "updated": out.Updated,
			"skipped": out.Skipped, "rejected": len(out.Rejected),
		})
		_, err := tx.AppendAudit(ctx, audit)
		return err
	})
	return out, err
}

func trimmedValues(row importRow) map[string]string {
	values := make(map[string]string, len(row.Values))
	for key, value := range row.Values {
		values[key] = strings.TrimSpace(value)
	}
	return values
}

// applyImportValues copies the importable fields (never student_number,
// status or timestamps).
func applyImportValues(st *repo.Student, values map[string]string) {
	st.FirstName = values["first_name"]
	st.LastName = values["last_name"]
	st.Program = values["program"]
	st.YearLevel = values["year_level"]
	st.Section = values["section"]
	if middle, ok := values["middle_name"]; ok {
		st.MiddleName = middle
	}
}

// missingRequired mirrors the NOT NULL model columns; blank sections and
// programs are meaningless in the roster, so they are required too. On
// update, middle_name stays optional (and is only overwritten when the CSV
// carries that column).
func missingRequired(values map[string]string) string {
	for _, field := range []struct{ key, label string }{
		{"first_name", "First name"}, {"last_name", "Last name"},
		{"program", "Program"}, {"year_level", "Year level"}, {"section", "Section"},
	} {
		if values[field.key] == "" {
			return field.label + " is required."
		}
	}
	return ""
}

func reject(row importRow, reason string) importRow {
	row.Reason = reason
	return row
}

// studentImport applies a POSTed roster and renders the report page.
func (s *Server) studentImport(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminFromContext(r)
	// Cap the request before any body parse (the CSRF field is form data).
	if r.ContentLength > maxImportCSVBytes {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgImportTooLarge)
		return
	}
	r.Body = stdhttp.MaxBytesReader(w, r.Body, maxImportCSVBytes)
	if err := r.ParseMultipartForm(maxImportCSVBytes); err != nil {
		var tooLarge *stdhttp.MaxBytesError
		if errors.As(err, &tooLarge) || strings.Contains(err.Error(), "request body too large") {
			s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgImportTooLarge)
			return
		}
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgImportUpload)
		return
	}
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	file, _, err := r.FormFile("roster")
	if err != nil {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgImportUpload)
		return
	}
	defer file.Close()
	var buf bytes.Buffer
	n, err := buf.ReadFrom(io.LimitReader(file, maxImportCSVBytes+1))
	if err != nil {
		var tooLarge *stdhttp.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgImportTooLarge)
			return
		}
		s.logger.Error("read roster", "error", err)
		s.internalError(w)
		return
	}
	if n > maxImportCSVBytes {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgImportTooLarge)
		return
	}
	header, rows, msg := parseStudentCSV(buf.Bytes())
	if msg != "" {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msg)
		return
	}
	now := s.now()
	outcome, err := applyStudentImport(r.Context(), s.store, rows, importOptions{
		UpdateExisting: r.PostFormValue("update_existing") == "true",
		UpdatePIN:      r.PostFormValue("update_pin") == "true",
		Now:            now,
		Audit: repo.AuditLog{
			AdminUserID: &user.ID, IPAddress: clientIP(r),
			Action: "student_import", Result: "success",
		},
	})
	if err != nil {
		s.logger.Error("import students", "error", err)
		s.internalError(w)
		return
	}
	data := importResultData{
		User: user, CSRF: rawCSRF(r), Active: "students",
		Created: outcome.Created, Updated: outcome.Updated,
		Skipped: outcome.Skipped, Rejected: len(outcome.Rejected),
	}
	for _, row := range outcome.Rejected {
		data.Errors = append(data.Errors, importErrorRow{
			Line: row.Line, Number: strings.TrimSpace(row.Values["student_number"]),
			Reason: row.Reason, Raw: row.Raw,
		})
	}
	report := importReportData{
		OwnerID: user.ID, CreatedAt: now, Header: header, Rows: data.Errors,
		Created: outcome.Created, Updated: outcome.Updated, Skipped: outcome.Skipped,
	}
	token, err := s.importReports.put(report, now)
	if err != nil {
		// Rows are committed; losing only the result token must not turn a
		// successful import into a 500. Render the same report inline.
		s.logger.Error("store import report", "error", err)
		w.Header().Set("Cache-Control", "no-store")
		s.renderAdmin(w, s.adminTemplate(adminStudentsImportPage), data)
		return
	}
	stdhttp.Redirect(w, r, importResultURL(token), stdhttp.StatusSeeOther)
}
