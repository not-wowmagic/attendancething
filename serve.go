package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	stdhttp "net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"attendancething/internal/cli"
	"attendancething/internal/config"
	"attendancething/internal/db"
	apphttp "attendancething/internal/http"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
	"attendancething/web"
)

// runServe implements `attendancething serve [--host H] [--port P] [--db PATH]`.
// Flags override the ATTENDANCE_* environment variables (see internal/config).
func runServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	host := fs.String("host", "", "listen host (default 0.0.0.0)")
	port := fs.Int("port", 0, "listen port (default 8000)")
	db := fs.String("db", "", "database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, cli.HelpText("serve"))
			return 0
		}
		fmt.Fprintf(stderr, "serve: %v\n", err)
		fmt.Fprint(stderr, cli.HelpText("serve"))
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "serve: unexpected arguments: %v\n", fs.Args())
		fmt.Fprint(stderr, cli.HelpText("serve"))
		return 2
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	cfg, err := config.Load(os.Getenv, func(msg string) { logger.Warn(msg) },
		config.Overrides{Host: *host, Port: *port, DatabasePath: *db})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveWithContext(ctx, cfg, logger, stderr)
}

// serveWithContext runs the HTTP server until ctx is cancelled or the
// listener fails.
func serveWithContext(ctx context.Context, cfg config.Config, logger *slog.Logger, stderr io.Writer) int {
	tmpl, err := web.Templates()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	loginTmpl, err := web.LoginTemplates()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	attTmpl, err := web.AttendanceTemplates()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	resultTmpl, err := web.ResultTemplates()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	adminTmpl, err := web.AdminTemplates()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	// Open (creating the parent directory if needed) and migrate the DB
	// before listening, so a bad database fails fast at startup.
	sqldb, err := db.Open(cfg.DatabasePath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer sqldb.Close()
	if err := migrate.Apply(ctx, sqldb); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	srv := apphttp.New(cfg, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl, adminTmpl, logger, repo.New(sqldb))
	httpServer := &stdhttp.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	listener, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	logger.Info("listening", "addr", listener.Addr().String())
	errCh := make(chan error, 1)
	go func() { errCh <- httpServer.Serve(listener) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		return 0
	case err := <-errCh:
		if err == stdhttp.ErrServerClosed {
			return 0
		}
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
}
