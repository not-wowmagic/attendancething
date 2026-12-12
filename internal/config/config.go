// Package config loads settings from the environment (with flag overrides),
// mirroring the Python app's ATTENDANCE_* variables. Listen host/port come
// from flags or defaults only (Python parity: uvicorn flags, no env vars).
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "time/tzdata" // embedded zoneinfo: Windows has no system tzdata.
)

const (
	defaultHost     = "0.0.0.0"
	defaultPort     = 8000
	defaultTimezone = "Asia/Manila"
	defaultDBPath   = "data/attendance.db"
)

// Config is the validated runtime configuration. Timezone is Location;
// Location.String() is its IANA name.
type Config struct {
	Host                 string
	Port                 int
	DatabasePath         string
	Location             *time.Location
	SecureCookies        bool
	SessionRetentionDays int
}

// Addr returns the listen address host:port.
func (c Config) Addr() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// Overrides carries serve-flag values; the zero value means "no override".
type Overrides struct {
	Host         string
	Port         int
	DatabasePath string
}

// Load builds a Config from getenv (usually os.Getenv), reporting the
// ignored-secret deprecation through warn (may be nil). It validates the
// timezone and, when the database directory already exists, that it is
// writable. A missing directory is allowed: serve wiring creates it on
// open (internal/db.Open MkdirAll), so a first run needs no manual setup.
func Load(getenv func(string) string, warn func(msg string), ov Overrides) (Config, error) {
	cfg := Config{
		Host:                 defaultHost,
		Port:                 defaultPort,
		SessionRetentionDays: 30,
	}
	// Flag overrides win over env: an overridden env value is not even
	// parsed, so a bad env value cannot fail a start that overrides it.
	if ov.DatabasePath != "" {
		cfg.DatabasePath = ov.DatabasePath
	} else if p, err := parseDatabaseURL(getenv("ATTENDANCE_DATABASE_URL")); err != nil {
		return Config{}, fmt.Errorf("ATTENDANCE_DATABASE_URL: %w", err)
	} else {
		cfg.DatabasePath = p
	}
	if ov.Port != 0 {
		cfg.Port = ov.Port
	}
	if ov.Host != "" {
		cfg.Host = ov.Host
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return Config{}, fmt.Errorf("port %d: want 1-65535", cfg.Port)
	}
	if raw := getenv("ATTENDANCE_SECURE_COOKIES"); raw != "" {
		b, err := parseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("ATTENDANCE_SECURE_COOKIES %q: want true/false", raw)
		}
		cfg.SecureCookies = b
	}
	if raw := getenv("ATTENDANCE_SESSION_RETENTION_DAYS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return Config{}, fmt.Errorf("ATTENDANCE_SESSION_RETENTION_DAYS %q: want a non-negative integer", raw)
		}
		cfg.SessionRetentionDays = n
	}
	// ATTENDANCE_SECRET_KEY is accepted and ignored: session tokens are
	// random and hashed at rest, so no signing key is used (Python parity:
	// the value was read but never used).
	if getenv("ATTENDANCE_SECRET_KEY") != "" && warn != nil {
		warn("ATTENDANCE_SECRET_KEY is set but ignored: session tokens are random and hashed at rest, no signing key is used")
	}
	tzName := envOr(getenv, "ATTENDANCE_TIMEZONE", defaultTimezone)
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return Config{}, fmt.Errorf("ATTENDANCE_TIMEZONE %q: %w", tzName, err)
	}
	cfg.Location = loc
	if err := validateDBPath(cfg.DatabasePath); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func envOr(getenv func(string) string, key, def string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return def
}

func parseBool(raw string) (bool, error) {
	switch strings.ToLower(raw) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, fmt.Errorf("not a bool")
	}
}

// parseDatabaseURL accepts sqlite:///path (including the sqlite:////abs
// form Python itself generates for POSIX absolute paths), bare paths, and
// an optional ?query suffix.
func parseDatabaseURL(raw string) (string, error) {
	if raw == "" {
		return filepath.FromSlash(defaultDBPath), nil
	}
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw = raw[:i]
	}
	switch {
	case strings.HasPrefix(raw, "sqlite:///"):
		rest := raw[len("sqlite:///"):]
		if rest == "" {
			return "", fmt.Errorf("empty database path")
		}
		return filepath.FromSlash(rest), nil
	case strings.HasPrefix(raw, "sqlite:"):
		return "", fmt.Errorf("unsupported database URL %q: want sqlite:///path or a bare path", raw)
	case strings.Contains(raw, "://"):
		return "", fmt.Errorf("unsupported database URL %q: want sqlite:///path or a bare path", raw)
	default:
		return filepath.FromSlash(raw), nil
	}
}

// validateDBPath fails fast when the database path is a directory, when
// an existing parent component is not a directory, or when an existing
// database directory is not writable (probed with a temp file, removed
// after). A missing parent directory passes: it is created at DB open.
func validateDBPath(dbPath string) error {
	if info, err := os.Stat(dbPath); err == nil && info.IsDir() {
		return fmt.Errorf("database path %q is a directory", dbPath)
	}
	dir := filepath.Dir(dbPath)
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // created by db.Open (MkdirAll) at serve wiring
		}
		return fmt.Errorf("database directory %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("database directory %q is not a directory", dir)
	}
	f, err := os.CreateTemp(dir, ".attendance-write-check-*")
	if err != nil {
		return fmt.Errorf("database directory %q is not writable: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}
