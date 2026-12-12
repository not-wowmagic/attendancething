// Package config loads settings from the environment (with flag overrides),
// mirroring the Python app's ATTENDANCE_* variables.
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
	DefaultHost     = "0.0.0.0"
	DefaultPort     = 8000
	DefaultTimezone = "Asia/Manila"
	DefaultDBPath   = "data/attendance.db"
)

// Config is the validated runtime configuration.
type Config struct {
	Host                 string
	Port                 int
	DatabasePath         string
	TimezoneName         string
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
	Host   string
	Port   int
	DBPath string
}

// Load builds a Config from getenv (usually os.Getenv), reporting the
// ignored-secret deprecation through warn (may be nil). It validates the
// timezone and that the database directory exists and is writable, without
// creating or migrating the database itself.
func Load(getenv func(string) string, warn func(msg string), ov Overrides) (Config, error) {
	cfg := Config{
		Host:                 envOr(getenv, "ATTENDANCE_HOST", DefaultHost),
		Port:                 DefaultPort,
		TimezoneName:         envOr(getenv, "ATTENDANCE_TIMEZONE", DefaultTimezone),
		SessionRetentionDays: 30,
	}
	// Flag overrides win over env: an overridden env value is not even
	// parsed, so a bad env value cannot fail a start that overrides it.
	if ov.DBPath != "" {
		cfg.DatabasePath = ov.DBPath
	} else if p, err := parseDatabaseURL(getenv("ATTENDANCE_DATABASE_URL")); err != nil {
		return Config{}, fmt.Errorf("ATTENDANCE_DATABASE_URL: %w", err)
	} else {
		cfg.DatabasePath = p
	}
	if ov.Port != 0 {
		cfg.Port = ov.Port
	} else if raw := getenv("ATTENDANCE_PORT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 65535 {
			return Config{}, fmt.Errorf("ATTENDANCE_PORT %q: want a number in 1-65535", raw)
		}
		cfg.Port = n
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
	if ov.Host != "" {
		cfg.Host = ov.Host
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return Config{}, fmt.Errorf("port %d: want 1-65535", cfg.Port)
	}
	loc, err := time.LoadLocation(cfg.TimezoneName)
	if err != nil {
		return Config{}, fmt.Errorf("ATTENDANCE_TIMEZONE %q: %w", cfg.TimezoneName, err)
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

// parseDatabaseURL accepts sqlite:///path, sqlite:////abs/path and bare paths.
func parseDatabaseURL(raw string) (string, error) {
	if raw == "" {
		return filepath.FromSlash(DefaultDBPath), nil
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
	case strings.HasPrefix(raw, "sqlite://"):
		return "", fmt.Errorf("unsupported database URL %q: want sqlite:///path or a bare path", raw)
	case strings.HasPrefix(raw, "sqlite:"):
		rest := raw[len("sqlite:"):]
		if rest == "" {
			return "", fmt.Errorf("empty database path")
		}
		return filepath.FromSlash(rest), nil
	case strings.Contains(raw, "://"):
		return "", fmt.Errorf("unsupported database URL %q: want sqlite:///path or a bare path", raw)
	default:
		return filepath.FromSlash(raw), nil
	}
}

// validateDBPath fails fast when the database directory is missing or not
// writable. It probes with a temp file and removes it; it never creates or
// touches the database file itself.
func validateDBPath(dbPath string) error {
	if info, err := os.Stat(dbPath); err == nil && info.IsDir() {
		return fmt.Errorf("database path %q is a directory", dbPath)
	}
	dir := filepath.Dir(dbPath)
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("database directory %q does not exist (create it first)", dir)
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
