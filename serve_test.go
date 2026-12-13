package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	stdhttp "net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"attendancething/internal/config"
)

func TestNewHTTPServerHardeningTimeouts(t *testing.T) {
	srv := newHTTPServer("127.0.0.1:8000", stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {}))
	if srv.Addr != "127.0.0.1:8000" || srv.Handler == nil {
		t.Fatalf("server addr/handler = %q/%v", srv.Addr, srv.Handler)
	}
	if srv.ReadHeaderTimeout != 10*time.Second {
		t.Errorf("ReadHeaderTimeout = %v, want 10s", srv.ReadHeaderTimeout)
	}
	if srv.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", srv.ReadTimeout)
	}
	if srv.WriteTimeout != 120*time.Second {
		t.Errorf("WriteTimeout = %v, want 120s (argon2 import allowance)", srv.WriteTimeout)
	}
	if srv.IdleTimeout != 60*time.Second {
		t.Errorf("IdleTimeout = %v, want 60s", srv.IdleTimeout)
	}
	if srv.MaxHeaderBytes != 32<<10 {
		t.Errorf("MaxHeaderBytes = %d, want 32768", srv.MaxHeaderBytes)
	}
}

func TestServeBadFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runServe([]string{"--bogus"}, &stdout, &stderr); code != 2 {
		t.Fatalf("runServe(--bogus) = %d, want 2; stderr %q", code, stderr.String())
	}
}

func TestServeMissingDBDirIsCreated(t *testing.T) {
	// PR-04 wiring: serve creates the missing DB directory (db.Open
	// MkdirAll), migrates, and serves instead of failing fast.
	port := freePort(t)
	dbPath := filepath.Join(t.TempDir(), "nope", "deep", "attendance.db")
	cfg, err := config.Load(func(string) string { return "" }, func(string) {},
		config.Overrides{Host: "127.0.0.1", Port: port, DatabasePath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- serveWithContext(ctx, cfg, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), &bytes.Buffer{})
	}()
	client := &stdhttp.Client{Timeout: 300 * time.Millisecond}
	deadline := time.Now().Add(5 * time.Second)
	ok := false
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + cfg.Addr() + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				ok = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if !ok {
		t.Fatal("server never answered /health 200 with a created DB dir")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not shut down after cancel")
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("db file in created dir: %v", err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func TestServeWithContextSmoke(t *testing.T) {
	port := freePort(t)
	cfg, err := config.Load(func(string) string { return "" }, func(string) {},
		config.Overrides{Host: "127.0.0.1", Port: port, DatabasePath: filepath.Join(t.TempDir(), "attendance.db")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- serveWithContext(ctx, cfg, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), &bytes.Buffer{})
	}()
	client := &stdhttp.Client{Timeout: 300 * time.Millisecond}
	base := "http://" + cfg.Addr()
	deadline := time.Now().Add(5 * time.Second)
	ok := false
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				ok = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if !ok {
		t.Fatal("server never answered /health 200")
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveWithContext = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not shut down after cancel")
	}
}
