package auth

import (
	"net/mail"
	"regexp"
	"strings"
)

// ValidationError describes invalid user input.
type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

func invalid(msg string) error { return &ValidationError{msg: msg} }

// Same rules as the Python backend: 8-20 characters of letters, digits, '.' and '_';
// no leading, trailing or consecutive '.'/'_'.
var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9](?:[._]?[a-zA-Z0-9])*$`)

func validateUsername(s string) error {
	if len(s) < 8 || len(s) > 20 || !usernameRe.MatchString(s) {
		return invalid("username must be 8-20 letters, digits, '.' or '_', without leading, trailing or repeated '.'/'_'")
	}
	return nil
}

func validateEmail(s string) error {
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Name != "" || addr.Address != s || len(s) > 254 || !strings.Contains(s[strings.LastIndex(s, "@"):], ".") {
		return invalid("email address is invalid")
	}
	return nil
}

// bcrypt only uses the first 72 bytes of a password.
func validatePassword(s string) error {
	if len(s) < 8 || len(s) > 72 {
		return invalid("password must be between 8 and 72 bytes")
	}
	return nil
}
