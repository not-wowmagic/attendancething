package auth

import (
	"errors"
	"unicode/utf8"
)

// MinPasswordRunes is the admin password minimum length. It is the only
// password rule Python enforces (app/main.py:494-495, user creation);
// PR-08 handlers consume this validator for create/change/reset.
const MinPasswordRunes = 12

// ErrPasswordTooShort carries Python's exact rejection message.
var ErrPasswordTooShort = errors.New("Admin passwords must contain at least 12 characters")

// ValidatePassword enforces the minimum length. Length counts runes
// (Unicode code points), matching Python's len() on str: a combining
// sequence such as "e" + U+0301 counts as two in both implementations.
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < MinPasswordRunes {
		return ErrPasswordTooShort
	}
	return nil
}
