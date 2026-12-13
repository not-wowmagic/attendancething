// Package http is the stdlib-based HTTP server: routing, security headers,
// structured request logging, /health, captive-portal probes, embedded
// static files, and template-rendered error pages.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	stdhttp "net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/config"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
	"attendancething/web"
)

var probePaths = []string{
	"/generate_204",
	"/gen_204",
	"/hotspot-detect.html",
	"/ncsi.txt",
	"/connecttest.txt",
}

// Server holds the dependencies of the HTTP handlers.
type Server struct {
	cfg        config.Config
	static     fs.FS
	tmpl       *template.Template
	loginTmpl  *template.Template
	attTmpl    *template.Template
	resultTmpl *template.Template
	admin      *web.AdminPages
	logger     *slog.Logger
	store      *repo.Store
	now        func() time.Time
	limiter    *auth.Limiter
	// expectedSchemaVersion is the max embedded migration version, computed
	// once at construction so /health never re-reads the embedded FS per
	// request (PR-14 item 125 load budget).
	expectedSchemaVersion int

	importReports *importReportStore
	pinDisplays   *pinDisplayStore

	// backupMu serializes backup target selection + VACUUM INTO (see
	// backup.go; same-second collisions would otherwise race).
	backupMu sync.Mutex
}

// New builds a Server. logger may be nil (defaults to stderr text
// logging); store may be nil (handlers then have no database and auth
// routes fail closed); admin may be nil (admin pages then 500 cleanly).
func New(cfg config.Config, static fs.FS, tmpl, loginTmpl, attTmpl, resultTmpl *template.Template, admin *web.AdminPages, logger *slog.Logger, store *repo.Store) *Server {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	expected := 0
	if migs, err := migrate.DefaultMigrations(); err != nil {
		// Fail-closed: /health stays 503 (expected 0), but log why instead
		// of leaving a permanent unexplained "database unavailable".
		logger.Error("load embedded migrations", "error", err)
	} else if len(migs) > 0 {
		expected = migs[len(migs)-1].Version
	} else {
		logger.Error("load embedded migrations", "error", "no migrations embedded")
	}
	return &Server{
		cfg: cfg, static: static, tmpl: tmpl, loginTmpl: loginTmpl,
		attTmpl: attTmpl, resultTmpl: resultTmpl, admin: admin, logger: logger,
		store: store, now: time.Now, limiter: auth.NewLimiter(),
		expectedSchemaVersion: expected,
		importReports:         newImportReportStore(),
		pinDisplays:           newPINDisplayStore(),
	}
}

// Handler returns the full middleware chain around the router.
func (s *Server) Handler() stdhttp.Handler {
	mux := stdhttp.NewServeMux()
	s.registerRoutes(mux)
	return s.wrap(mux)
}

func (s *Server) registerRoutes(mux *stdhttp.ServeMux) {
	mux.HandleFunc("GET /health", s.health)
	for _, p := range probePaths {
		mux.HandleFunc("GET "+p, probe)
	}
	mux.Handle("GET /static/", stdhttp.StripPrefix("/static/", s.serveStatic()))
	mux.HandleFunc("GET /{$}", s.publicForm)
	mux.HandleFunc("POST /attendance", s.attendanceSubmit)
	mux.HandleFunc("POST /attendance/checkout", s.attendanceCheckout)
	mux.HandleFunc("GET /admin/login", s.loginPage)
	mux.HandleFunc("POST /admin/login", s.loginPost)
	mux.Handle("GET /admin", s.SessionAuth(s.RequireRole(auth.RoleViewer, stdhttp.HandlerFunc(s.dashboardPage))))
	mux.Handle("GET /admin/dashboard.json", s.SessionAuth(s.RequireRole(auth.RoleViewer, stdhttp.HandlerFunc(s.dashboardJSON))))
	mux.Handle("GET /admin/events", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventsPage))))
	mux.Handle("POST /admin/events", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventsCreate))))
	mux.Handle("GET /admin/events/{id}", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventDetail))))
	mux.Handle("GET /admin/events/{id}/qr.png", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventQR))))
	mux.Handle("GET /admin/events/{id}/poster", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventPoster))))
	mux.Handle("GET /admin/events/{id}/edit", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventEditPage))))
	mux.Handle("POST /admin/events/{id}/edit", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventEditPost))))
	mux.Handle("GET /admin/events/{id}/bulk-assign", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.bulkAssignPageGET))))
	mux.Handle("POST /admin/events/{id}/bulk-assign", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.bulkAssignPreview))))
	mux.Handle("POST /admin/events/{id}/bulk-assign/apply", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.bulkAssignApply))))
	mux.Handle("POST /admin/events/{id}/participants/{student_id}/remove", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventParticipantRemove))))
	mux.Handle("POST /admin/events/{id}/assign-all", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventAssignAll))))
	mux.Handle("POST /admin/events/{id}/rotate-code", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventRotateCode))))
	mux.Handle("POST /admin/events/{id}/close", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.eventClose))))
	mux.Handle("GET /admin/events/{id}/report.csv", s.SessionAuth(s.RequireRole(auth.RoleViewer, stdhttp.HandlerFunc(s.csvReport))))
	mux.Handle("GET /admin/events/{id}/report.pdf", s.SessionAuth(s.RequireRole(auth.RoleViewer, stdhttp.HandlerFunc(s.pdfReport))))
	mux.Handle("GET /admin/students", s.SessionAuth(s.RequireRole(auth.RoleStaff, stdhttp.HandlerFunc(s.studentsPage))))
	mux.Handle("POST /admin/students/import", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.studentImport))))
	mux.Handle("GET /admin/students/import/errors", s.SessionAuth(s.RequireRole(auth.RoleStaff, stdhttp.HandlerFunc(s.studentImportErrors))))
	mux.Handle("GET /admin/students/import/result", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.studentImportResult))))
	mux.Handle("POST /admin/students/{id}/regenerate-pin", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.studentRegeneratePIN))))
	mux.Handle("GET /admin/students/{id}/pin", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.studentPINPage))))
	mux.Handle("GET /admin/students/{id}/edit", s.SessionAuth(s.RequireRole(auth.RoleStaff, stdhttp.HandlerFunc(s.studentEditPage))))
	mux.Handle("POST /admin/students/{id}/edit", s.SessionAuth(s.RequireRole(auth.RoleStaff, stdhttp.HandlerFunc(s.studentEditPost))))
	mux.Handle("POST /admin/manual-attendance", s.SessionAuth(s.RequireRole(auth.RoleStaff, stdhttp.HandlerFunc(s.manualAttendance))))
	mux.Handle("GET /admin/sessions", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.sessionsPage))))
	mux.Handle("POST /admin/sessions/{id}/override", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.sessionOverride))))
	mux.Handle("GET /admin/users", s.SessionAuth(s.RequireRole(auth.RoleSuperAdmin, stdhttp.HandlerFunc(s.usersPage))))
	mux.Handle("POST /admin/users", s.SessionAuth(s.RequireRole(auth.RoleSuperAdmin, stdhttp.HandlerFunc(s.createUser))))
	mux.Handle("POST /admin/users/{id}/toggle-active", s.SessionAuth(s.RequireRole(auth.RoleSuperAdmin, stdhttp.HandlerFunc(s.toggleUserActive))))
	mux.Handle("POST /admin/users/{id}/password-reset", s.SessionAuth(s.RequireRole(auth.RoleSuperAdmin, stdhttp.HandlerFunc(s.adminPasswordReset))))
	mux.Handle("GET /admin/account/password", s.SessionAuth(s.RequireRole(auth.RoleViewer, stdhttp.HandlerFunc(s.accountPasswordPage))))
	mux.Handle("POST /admin/account/password", s.SessionAuth(s.RequireRole(auth.RoleViewer, stdhttp.HandlerFunc(s.accountPasswordPost))))
	mux.Handle("GET /admin/audit", s.SessionAuth(s.RequireRole(auth.RoleSuperAdmin, stdhttp.HandlerFunc(s.auditPage))))
	mux.Handle("POST /admin/backup", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.backup))))
	mux.Handle("GET /admin/backups", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.backupsPage))))
	mux.Handle("GET /admin/backups/{id}/download", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.backupDownload))))
	mux.Handle("POST /admin/backups/{id}/verify", s.SessionAuth(s.RequireRole(auth.RoleEventAdmin, stdhttp.HandlerFunc(s.backupVerify))))
	mux.Handle("GET /admin/maintenance/prune-preview", s.SessionAuth(s.RequireRole(auth.RoleSuperAdmin, stdhttp.HandlerFunc(s.prunePreviewPage))))
	mux.Handle("POST /admin/logout",
		s.SessionAuth(s.RequireRole(auth.RoleViewer, stdhttp.HandlerFunc(s.logoutPost))))
	mux.HandleFunc("/", s.notFound)
}

// pathID parses a positive integer {id} path segment shared by the admin
// detail/action routes.
func pathID(r *stdhttp.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// Body-size caps for POST requests (PR-14 item 121, final documented
// limits): every form post in this app is a handful of fields, so 64 KiB is
// generous headroom; the roster import is a file upload and keeps its
// phase-6 cap of 2 MiB (students_import.go). The bodyLimit middleware
// enforces both before any handler reads the body and answers 413.
const (
	maxFormBodyBytes   = 64 << 10
	maxImportBodyBytes = 2 << 20
)

// wrap applies the middleware chain. requestLog is outermost so panics
// recovered below still emit a status=500 request line; recovery wraps
// everything inside requestLog (handlers, bodyLimit, securityHeaders) so a
// panic in any of them renders the templated 500 page.
func (s *Server) wrap(next stdhttp.Handler) stdhttp.Handler {
	h := securityHeaders(next)
	h = s.bodyLimit(h)
	h = s.recoverPanic(h)
	h = requestLog(s.logger, h)
	return h
}

// bodyLimit caps POST bodies before routing: it reads at most limit+1
// bytes (limit from the caps above, import route excepted), answers the
// templated 413 when the body is larger — for chunked bodies too, where
// ContentLength cannot be trusted — and otherwise replaces the body with
// the buffered copy wrapped in MaxBytesReader as a second guard. Buffering
// is safe here because both caps are small and the import handler already
// buffered the whole file. The import route answers its domain-specific
// 400 copy instead of 413 (see the over-limit branch).
func (s *Server) bodyLimit(next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if r.Method != stdhttp.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		isImport := r.URL.Path == "/admin/students/import"
		limit := maxFormBodyBytes
		if isImport {
			limit = maxImportBodyBytes
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
		_ = r.Body.Close()
		if err != nil {
			s.writeError(w, stdhttp.StatusBadRequest, "Bad request", "The request body could not be read.")
			return
		}
		if len(data) > limit {
			if isImport {
				// The import route keeps its domain-specific oversize copy
				// (400 + msgImportTooLarge, pinned since PR-07) instead of
				// the generic 413 every form route gets.
				s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgImportTooLarge)
				return
			}
			s.writeError(w, stdhttp.StatusRequestEntityTooLarge, "Request too large", "The submitted data is too large.")
			return
		}
		r.Body = stdhttp.MaxBytesReader(w, io.NopCloser(bytes.NewReader(data)), int64(limit))
		r.ContentLength = int64(len(data))
		next.ServeHTTP(w, r)
	})
}

// serveStatic serves embedded files, routing directories and missing files
// to the templated 404 page instead of a directory listing or plain text.
func (s *Server) serveStatic() stdhttp.Handler {
	files := stdhttp.FileServerFS(s.static)
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" || !fs.ValidPath(name) {
			s.notFound(w, r)
			return
		}
		info, err := fs.Stat(s.static, name)
		if err != nil || info.IsDir() {
			s.notFound(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}

// healthResponse is the readiness body (PR-14 item 123, divergence D44):
// status ok + db ok + the applied schema version when ready; otherwise
// 503 with a generic detail (never the underlying error or a path).
type healthResponse struct {
	Status        string `json:"status"`
	DB            string `json:"db"`
	SchemaVersion int    `json:"schema_version"`
	Time          string `json:"time"`
	Offline       bool   `json:"offline"`
	Detail        string `json:"detail,omitempty"`
}

func (s *Server) health(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	body := healthResponse{
		Status:  "error",
		DB:      "error",
		Time:    time.Now().In(s.locationOrUTC()).Format(time.RFC3339),
		Offline: true,
	}
	write := func(code int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
	if s.store == nil || s.expectedSchemaVersion <= 0 {
		body.Detail = "database unavailable"
		write(stdhttp.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		body.Detail = "database unavailable"
		write(stdhttp.StatusServiceUnavailable)
		return
	}
	body.DB = "ok"
	version, err := s.store.SchemaVersion(ctx)
	if err != nil {
		body.Detail = "migrations pending"
		write(stdhttp.StatusServiceUnavailable)
		return
	}
	body.SchemaVersion = version
	switch {
	case version < s.expectedSchemaVersion:
		body.Detail = "migrations pending"
		write(stdhttp.StatusServiceUnavailable)
	case version > s.expectedSchemaVersion:
		body.Detail = "database schema is newer than this binary"
		write(stdhttp.StatusServiceUnavailable)
	default:
		body.Status = "ok"
		write(stdhttp.StatusOK)
	}
}

func probe(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	stdhttp.Redirect(w, r, "/", stdhttp.StatusFound)
}

func (s *Server) notFound(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	s.writeError(w, stdhttp.StatusNotFound, "Not found", "The page you requested does not exist.")
}

type errorData struct {
	Code    int
	Title   string
	Message string
}

func (s *Server) writeError(w stdhttp.ResponseWriter, code int, title, message string) {
	if s.tmpl == nil {
		stdhttp.Error(w, httpStatusText(code), code)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := s.tmpl.ExecuteTemplate(w, "base", errorData{Code: code, Title: title, Message: message}); err != nil {
		s.logger.Error("render error page", "error", err)
	}
}

func httpStatusText(code int) string {
	if code == stdhttp.StatusNotFound {
		return "404 not found"
	}
	return "500 internal server error"
}

func securityHeaders(next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

// recorder tracks the response status and whether anything was written;
// requestLog reads status, panic recovery reads wrote.
type recorder struct {
	stdhttp.ResponseWriter
	status int
	wrote  bool
}

func (r *recorder) WriteHeader(code int) {
	r.status = code
	r.wrote = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	r.wrote = true
	return r.ResponseWriter.Write(b)
}

func requestLog(logger *slog.Logger, next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// auditActionInternalError is the audit action for a recovered panic
// (PR-14 item 122). Result is "error"; metadata carries only method+path.
const auditActionInternalError = "internal_error"

// recoverPanic renders the templated 500 page when a handler panics before
// anything was written. It logs the panic value server-side only (never in
// the response: no stack, no goroutine dump, no panic text) and appends an
// internal_error audit row with method+path metadata — no secrets, no
// query string. The audit runs even when a partial response was already
// written (status line already sent); rendering is skipped only then.
func (s *Server) recoverPanic(next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		rec := &recorder{ResponseWriter: w}
		defer func() {
			if v := recover(); v != nil {
				s.logger.Error("panic", "error", v, "method", r.Method, "path", r.URL.Path)
				if s.store != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					s.audit(ctx, auditActionInternalError, "error", nil, clientIP(r),
						metadataJSON(map[string]string{"method": r.Method, "path": r.URL.Path}))
					cancel()
				}
				if !rec.wrote {
					s.internalError(w)
				}
			}
		}()
		next.ServeHTTP(rec, r)
	})
}
