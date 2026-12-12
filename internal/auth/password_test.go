package auth

import (
	"strings"
	"testing"
)

// Fixture PHC constants below were generated with Python's argon2-cffi
// (the app's own hasher) for synthetic passwords that exist only here:
//
//	python -c "from argon2 import PasswordHasher; print(PasswordHasher(time_cost=2, memory_cost=19456, parallelism=1).hash('fixture-password-one-synthetic'))"
//	python -c "from argon2 import PasswordHasher; print(PasswordHasher(time_cost=2, memory_cost=65536, parallelism=1).hash('fixture-password-two-synthetic'))"
//
// They are test fixtures, not production secrets.
const (
	pythonDefaultPHC  = "$argon2id$v=19$m=19456,t=2,p=1$QcSaw6kkGdF0VyKOMxlJew$28ypq7inGVFJ7CZ/QV2sjfVjQXqyDEamnofe9WKaodo"
	pythonDefaultPass = "fixture-password-one-synthetic"
	pythonHighMemPHC  = "$argon2id$v=19$m=65536,t=2,p=1$EHXSbSOkHPJUYmP0qSCc/g$486z+gNqccbImc3yLZefBWY8XrrDzggxap871lcxKcw"
	pythonHighMemPass = "fixture-password-two-synthetic"
	dummyPHCPassword  = "dummy-timing-password-synthetic-do-not-use"
)

func TestPythonFixtureVectorsVerify(t *testing.T) {
	if !VerifyPassword(pythonDefaultPHC, pythonDefaultPass) {
		t.Fatal("Python default-params hash must verify in Go")
	}
	if VerifyPassword(pythonDefaultPHC, "wrong-password") {
		t.Fatal("wrong password must not verify (default vector)")
	}
	if !VerifyPassword(pythonHighMemPHC, pythonHighMemPass) {
		t.Fatal("Python higher-memory hash must parse+verify in Go")
	}
	if VerifyPassword(pythonHighMemPHC, pythonDefaultPass) {
		t.Fatal("wrong password must not verify (highmem vector)")
	}
}

func TestDummyPHCIsValidHash(t *testing.T) {
	if !VerifyPassword(DummyPHC, dummyPHCPassword) {
		t.Fatal("DummyPHC must be a valid PHC for its synthetic throwaway password")
	}
	if VerifyPassword(DummyPHC, "anything-else") {
		t.Fatal("DummyPHC must reject other passwords")
	}
}

func TestParsePHCReadsStoredParams(t *testing.T) {
	p, err := parsePHC(pythonHighMemPHC)
	if err != nil {
		t.Fatal(err)
	}
	if p.memoryKiB != 65536 || p.timeCost != 2 || p.parallelism != 1 {
		t.Fatalf("params = %+v, want m=65536 t=2 p=1", p)
	}
	if len(p.salt) != 16 || len(p.hash) != 32 {
		t.Fatalf("salt/hash lens = %d/%d, want 16/32", len(p.salt), len(p.hash))
	}
}

func TestHashPasswordRoundTrip(t *testing.T) {
	h1, err := HashPassword("correct horse synthetic staple")
	if err != nil {
		t.Fatal(err)
	}
	h2, err := HashPassword("correct horse synthetic staple")
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h2 {
		t.Fatal("two hashes of one password must differ (random salt)")
	}
	wantPrefix := "$argon2id$v=19$m=19456,t=2,p=1$"
	if !strings.HasPrefix(h1, wantPrefix) {
		t.Fatalf("hash = %q, want prefix %q", h1, wantPrefix)
	}
	p, err := parsePHC(h1)
	if err != nil {
		t.Fatal(err)
	}
	if p.memoryKiB != defaultMemoryKiB || p.timeCost != defaultTimeCost || p.parallelism != defaultParallelism {
		t.Fatalf("new-hash params = %+v, want Python defaults", p)
	}
	if !VerifyPassword(h1, "correct horse synthetic staple") {
		t.Fatal("fresh hash must verify")
	}
	if VerifyPassword(h1, "correct horse synthetic staple!") {
		t.Fatal("fresh hash must reject a wrong password")
	}
}

func TestMalformedPHCFailsClosed(t *testing.T) {
	valid := pythonDefaultPHC
	cases := map[string]string{
		"empty":             "",
		"no structure":      "not-a-phc",
		"argon2i":           strings.Replace(valid, "argon2id", "argon2i", 1),
		"old version":       strings.Replace(valid, "v=19", "v=16", 1),
		"missing version":   strings.Replace(valid, "$v=19$", "$", 1),
		"missing p":         strings.Replace(valid, ",p=1", "", 1),
		"unknown param":     strings.Replace(valid, "p=1", "p=1,x=9", 1),
		"duplicate param":   strings.Replace(valid, "t=2", "t=2,t=3", 1),
		"non-numeric param": strings.Replace(valid, "t=2", "t=two", 1),
		"param no equals":   strings.Replace(valid, "t=2", "t2", 1),
		"zero time":         strings.Replace(valid, "t=2", "t=0", 1),
		"zero parallelism":  strings.Replace(valid, "p=1", "p=0", 1),
		"huge parallelism":  strings.Replace(valid, "p=1", "p=99", 1),
		"huge memory":       strings.Replace(valid, "m=19456", "m=999999999", 1),
		"tiny memory":       strings.Replace(valid, "m=19456", "m=4", 1),
		"bad salt b64":      strings.Replace(valid, "QcSaw6kkGdF0VyKOMxlJew", "!!!not-b64!!!", 1),
		"padded salt b64":   strings.Replace(valid, "QcSaw6kkGdF0VyKOMxlJew", "QcSaw6kkGdF0VyKOMxlJew==", 1),
		"short salt":        "$argon2id$v=19$m=19456,t=2,p=1$AAAA$28ypq7inGVFJ7CZ/QV2sjfVjQXqyDEamnofe9WKaodo",
		"short hash":        "$argon2id$v=19$m=19456,t=2,p=1$QcSaw6kkGdF0VyKOMxlJew$AAAA",
		"bad hash b64":      "$argon2id$v=19$m=19456,t=2,p=1$QcSaw6kkGdF0VyKOMxlJew$%%%",
		"extra field":       valid + "$extra",
	}
	for name, stored := range cases {
		if _, err := parsePHC(stored); err == nil {
			t.Errorf("%s: parsePHC(%q) succeeded, want error", name, stored)
		}
		if VerifyPassword(stored, pythonDefaultPass) {
			t.Errorf("%s: VerifyPassword must fail closed", name)
		}
	}
}
