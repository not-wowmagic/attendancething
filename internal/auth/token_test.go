package auth

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestDigestKnownVectors(t *testing.T) {
	// SHA-256 test vectors (independent of this implementation).
	if got := Digest(""); got != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("Digest(\"\") = %q", got)
	}
	if got := Digest("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("Digest(\"abc\") = %q", got)
	}
}

func TestMatchesDigest(t *testing.T) {
	stored := Digest("raw-token-value")
	if !MatchesDigest(stored, "raw-token-value") {
		t.Fatal("matching raw token must pass")
	}
	if MatchesDigest(stored, "other-token-value") {
		t.Fatal("different raw token must fail")
	}
	if MatchesDigest("", "raw-token-value") {
		t.Fatal("empty stored hash must fail")
	}
	if MatchesDigest(stored, "") {
		t.Fatal("empty raw token must fail against a real hash")
	}
}

func TestNewTokenShape(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("two minted tokens must differ")
	}
	if len(a) != 43 {
		t.Fatalf("token length = %d, want 43 (32 bytes, raw URL encoding)", len(a))
	}
	if strings.ContainsAny(a, "+/=") {
		t.Fatalf("token %q is not URL-safe unpadded", a)
	}
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) != TokenBytes {
		t.Fatalf("decoded token = %d bytes, err %v; want 32 bytes", len(raw), err)
	}
	if SessionLifetime != 12*time.Hour {
		t.Fatalf("SessionLifetime = %v, want 12h (Python parity)", SessionLifetime)
	}
}
