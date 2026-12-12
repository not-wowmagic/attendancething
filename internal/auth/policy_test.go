package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestValidatePasswordBoundaries(t *testing.T) {
	cases := []struct {
		name     string
		password string
		wantErr  bool
	}{
		{"empty", "", true},
		{"11 ascii", strings.Repeat("a", 11), true},
		{"12 ascii", strings.Repeat("a", 12), false},
		{"longer", strings.Repeat("a", 64), false},
		// Runes, not bytes: ä/ö are 2 bytes but 1 rune each.
		{"11 runes multibyte", "pässwörd123", true},   // 11 runes, 13 bytes
		{"12 runes multibyte", "pässwörd1234", false}, // 12 runes
		{"11 emoji", strings.Repeat("😀", 11), true},
		{"12 emoji", strings.Repeat("😀", 12), false},
		// Python len() counts code points: "e" + combining acute = 2.
		{"12 runes combining", strings.Repeat("e\u0301", 6), false},
		{"10 runes combining", strings.Repeat("e\u0301", 5), true},
	}
	for _, c := range cases {
		err := ValidatePassword(c.password)
		if c.wantErr && !errors.Is(err, ErrPasswordTooShort) {
			t.Errorf("%s: err = %v, want ErrPasswordTooShort", c.name, err)
		}
		if !c.wantErr && err != nil {
			t.Errorf("%s: err = %v, want nil", c.name, err)
		}
	}
	if ErrPasswordTooShort.Error() != "Admin passwords must contain at least 12 characters" {
		t.Fatalf("message = %q, want Python parity", ErrPasswordTooShort.Error())
	}
}
