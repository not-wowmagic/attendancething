// Package auth holds authentication primitives: argon2id password hashing
// in PHC string form, session/CSRF tokens hashed at rest, role levels, the
// password policy, and the login rate limiter. HTTP wiring lives in
// internal/http.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// New-hash parameters mirror Python's hasher (app/security.py:16:
// PasswordHasher(time_cost=2, memory_cost=19456, parallelism=1)). Verify
// always uses the parameters parsed from the stored PHC string, never
// these defaults.
const (
	defaultTimeCost    = 2
	defaultMemoryKiB   = 19456
	defaultParallelism = 1
	passwordSaltLen    = 16
	passwordKeyLen     = 32
)

// Sanity bounds for parameters parsed from a stored hash. A stored value
// drives an intentionally expensive KDF, so absurd parameters fail closed
// instead of allocating unbounded memory. The bounds are far above the
// Python defaults and above any hash Python would produce.
const (
	maxMemoryKiB    = 262144 // 256 MiB
	maxTimeCost     = 20
	maxParallelism  = 16
	minSaltLenBytes = 8
	maxSaltLenBytes = 64
	minHashLenBytes = 16
	maxHashLenBytes = 64
)

// DummyPHC is a precomputed, valid argon2id PHC string (Python params)
// generated with Python's argon2-cffi for a synthetic throwaway password;
// it guards no account and the password is never used to authenticate
// anyone. The login handler verifies against it for unknown usernames so
// the timing path matches a wrong-password attempt (result discarded).
const DummyPHC = "$argon2id$v=19$m=19456,t=2,p=1$K2pGAdz2JlWSojDR16420Q$w8b5gDon0c0rbn/3vB13l55ZlC7ann4gOUzFscV5sdw"

// phcParams are the cost parameters parsed from a PHC string.
type phcParams struct {
	memoryKiB   uint32
	timeCost    uint32
	parallelism uint32
	salt        []byte
	hash        []byte
}

var errMalformedPHC = errors.New("malformed PHC hash")

// parsePHC parses an argon2id PHC string of the form
// $argon2id$v=19$m=<KiB>,t=<n>,p=<n>$<salt>$<hash> (base64 without padding,
// as emitted by Python's argon2-cffi). Anything else is an error.
func parsePHC(stored string) (phcParams, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return phcParams{}, fmt.Errorf("%w: want $argon2id$v=19$m=..,t=..,p=..$salt$hash", errMalformedPHC)
	}
	if parts[2] != "v=19" {
		return phcParams{}, fmt.Errorf("%w: unsupported version %q", errMalformedPHC, parts[2])
	}
	var p phcParams
	seen := map[string]bool{}
	for _, kv := range strings.Split(parts[3], ",") {
		key, val, ok := strings.Cut(kv, "=")
		if !ok {
			return phcParams{}, fmt.Errorf("%w: bad parameter %q", errMalformedPHC, kv)
		}
		if seen[key] {
			return phcParams{}, fmt.Errorf("%w: duplicate parameter %q", errMalformedPHC, key)
		}
		seen[key] = true
		n, err := strconv.ParseUint(val, 10, 32)
		if err != nil {
			return phcParams{}, fmt.Errorf("%w: parameter %s=%q: %v", errMalformedPHC, key, val, err)
		}
		switch key {
		case "m":
			p.memoryKiB = uint32(n)
		case "t":
			p.timeCost = uint32(n)
		case "p":
			p.parallelism = uint32(n)
		default:
			return phcParams{}, fmt.Errorf("%w: unknown parameter %q", errMalformedPHC, key)
		}
	}
	for _, key := range []string{"m", "t", "p"} {
		if !seen[key] {
			return phcParams{}, fmt.Errorf("%w: missing parameter %q", errMalformedPHC, key)
		}
	}
	if p.parallelism < 1 || p.parallelism > maxParallelism {
		return phcParams{}, fmt.Errorf("%w: parallelism %d out of range", errMalformedPHC, p.parallelism)
	}
	if p.timeCost < 1 || p.timeCost > maxTimeCost {
		return phcParams{}, fmt.Errorf("%w: time cost %d out of range", errMalformedPHC, p.timeCost)
	}
	if p.memoryKiB < 8*p.parallelism || p.memoryKiB > maxMemoryKiB {
		return phcParams{}, fmt.Errorf("%w: memory %d KiB out of range", errMalformedPHC, p.memoryKiB)
	}
	enc := base64.RawStdEncoding
	salt, err := enc.DecodeString(parts[4])
	if err != nil || len(salt) < minSaltLenBytes || len(salt) > maxSaltLenBytes {
		return phcParams{}, fmt.Errorf("%w: bad salt", errMalformedPHC)
	}
	hash, err := enc.DecodeString(parts[5])
	if err != nil || len(hash) < minHashLenBytes || len(hash) > maxHashLenBytes {
		return phcParams{}, fmt.Errorf("%w: bad hash", errMalformedPHC)
	}
	p.salt, p.hash = salt, hash
	return p, nil
}

// HashPassword hashes password with the Python-parity default parameters
// and a fresh random salt, returning an argon2id PHC string.
func HashPassword(password string) (string, error) {
	salt := make([]byte, passwordSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("hash password: read salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, defaultTimeCost, defaultMemoryKiB, defaultParallelism, passwordKeyLen)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		defaultMemoryKiB, defaultTimeCost, defaultParallelism,
		enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// VerifyPassword reports whether supplied matches the stored PHC string.
// Parameters come from the stored string. Any malformed stored value
// fails closed (false), mirroring Python's verify_password
// (app/security.py:23-27).
func VerifyPassword(stored, supplied string) bool {
	p, err := parsePHC(stored)
	if err != nil {
		return false
	}
	if p.parallelism > 255 { // parsePHC already caps at 16; explicit bound for the conversion below
		return false
	}
	computed := argon2.IDKey([]byte(supplied), p.salt, p.timeCost, p.memoryKiB, uint8(p.parallelism), uint32(len(p.hash)))
	return subtle.ConstantTimeCompare(computed, p.hash) == 1
}
