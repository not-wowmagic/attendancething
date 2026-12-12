// Package http is the stdlib-based HTTP server: routing, security headers,
// structured request logging, /health, captive-portal probes, embedded
// static files, and template-rendered error pages.
package http

import (
	"encoding/json"
	"html/template"
	"io/fs"
	"log/slog"
	stdhttp "net/http"
	"os"
	"time"

	"attendancething/internal/config"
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
	cfg    config.Config
	static fs.FS
	tmpl   *template.Template
	logger *slog.Logger
}

// New builds a Server. logger may be nil (defaults to stderr text logging).
func New(cfg config.Config, static fs.FS, tmpl *template.Template, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	return &Server{cfg: cfg, static: static, tmpl: tmpl, logger: logger}
}

// Handler returns the full middleware chain around the router.
func (s *Server) Handler() stdhttp.Handler {
	mux := stdhttp.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	for _, p := range probePaths {
		mux.HandleFunc("GET "+p, probe)
	}
	mux.Handle("GET /static/", stdhttp.StripPrefix("/static/", stdhttp.FileServerFS(s.static)))
	mux.HandleFunc("/", s.notFound)
	var h stdhttp.Handler = mux
	h = requestLog(s.logger, h)
	h = securityHeaders(h)
	h = recoverPanic(s.logger, h)
	return h
}

type healthResponse struct {
	Status  string `json:"status"`
	Time    string `json:"time"`
	Offline bool   `json:"offline"`
}

func (s *Server) health(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	loc := s.cfg.Location
	if loc == nil {
		loc = time.UTC
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(healthResponse{
		Status:  "ok",
		Time:    time.Now().In(loc).Format(time.RFC3339),
		Offline: true,
	})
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if s.tmpl == nil {
		stdhttp.Error(w, httpStatusText(code), code)
		return
	}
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

type statusRecorder struct {
	stdhttp.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func requestLog(logger *slog.Logger, next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func recoverPanic(logger *slog.Logger, next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				logger.Error("panic", "error", rec, "path", r.URL.Path)
				// Best effort: headers may already be sent.
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(stdhttp.StatusInternalServerError)
				_, _ = w.Write([]byte("500 internal server error"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}
