package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"time"
)

// SessionLifetime is the admin login-session lifetime: Python sets
// expires_at = utcnow() + 12h (app/security.py:46) and cookie max_age=43200
// (app/main.py:171-172).
const SessionLifetime = 12 * time.Hour

// PublicSessionLifetime is the public attendance session/CSRF cookie
// lifetime: Python max_age=86400 on both cookies (app/main.py:116-117).
// AttendanceSession rows carry no expiry column, so Go derives expiry
// from first_seen + this lifetime (see internal/http public sessions).
const PublicSessionLifetime = 24 * time.Hour

// TokenBytes is the entropy of a session/CSRF token: Python uses
// secrets.token_urlsafe(32) (app/security.py:39).
const TokenBytes = 32

// NewToken returns a fresh random token: 32 crypto/rand bytes, URL-safe
// encoded without padding (43 characters), matching Python's
// secrets.token_urlsafe(32) shape.
func NewToken() (string, error) {
	b := make([]byte, TokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("mint token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Digest is the SHA-256 hex digest stored at rest for a token
// (Python digest(), app/security.py:30-31).
func Digest(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// MatchesDigest reports whether raw hashes to storedHash, comparing the
// hashes in constant time (hmac.Equal). Raw values are never compared
// directly (Python matches_digest, app/security.py:34-35).
func MatchesDigest(storedHash, raw string) bool {
	return hmac.Equal([]byte(storedHash), []byte(Digest(raw)))
}
