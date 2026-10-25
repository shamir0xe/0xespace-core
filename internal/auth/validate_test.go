package auth

import (
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestValidateUsername(t *testing.T) {
	for name, ok := range map[string]bool{
		"shamir0xe":             true,
		"john.doe_99":           true,
		"a1234567":              true,
		"abcdefghij0123456789":  true,
		"short":                 false,
		"abcdefghij01234567890": false, // 21 chars
		"_leading1":             false,
		"trailing1_":            false,
		"double..dot":           false,
		"mixed._sep":            false,
		"has space1":            false,
		"ünïcode123":            false,
	} {
		if got := validateUsername(name) == nil; got != ok {
			t.Errorf("validateUsername(%q) valid=%v, want %v", name, got, ok)
		}
	}
}

func TestValidateEmail(t *testing.T) {
	for email, ok := range map[string]bool{
		"jane@example.com":        true,
		"jane.doe+tag@sub.ex.io":  true,
		"jane@localhost":          false,
		"Jane <jane@example.com>": false,
		"jane@example.com junk":   false,
		"not-an-email":            false,
	} {
		if got := validateEmail(email) == nil; got != ok {
			t.Errorf("validateEmail(%q) valid=%v, want %v", email, got, ok)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	if validatePassword("1234567") == nil {
		t.Error("7 bytes should be rejected")
	}
	if validatePassword("12345678") != nil {
		t.Error("8 bytes should be accepted")
	}
	if validatePassword(strings.Repeat("a", 73)) == nil {
		t.Error("73 bytes should be rejected (bcrypt limit)")
	}
}

func TestBearerTokenIsRandomAndStoredHashed(t *testing.T) {
	plain1, id1 := newBearerToken()
	plain2, _ := newBearerToken()
	if plain1 == plain2 {
		t.Fatal("tokens must be random")
	}
	if len(plain1) != 43 || len(id1) != 64 {
		t.Fatalf("unexpected lengths: plain=%d id=%d", len(plain1), len(id1))
	}
	if id1 == plain1 || hashToken(plain1) != id1 {
		t.Fatal("the stored id must be the hash of the token")
	}
}

func TestNewCodeIsSixDigits(t *testing.T) {
	re := regexp.MustCompile(`^\d{6}$`)
	for range 100 {
		c, err := newCode()
		if err != nil || !re.MatchString(c) {
			t.Fatalf("bad code %q (err %v)", c, err)
		}
	}
}

// pythonBcryptHash was produced by the Python backend's bcrypt 4.2.1:
// bcrypt.hashpw(b"correct horse battery", bcrypt.gensalt())
const pythonBcryptHash = "$2b$12$BOsqoTZNRYv9MaRczg121OlgMKkr1Q0qKR0P0W6UyveKf2drs3SvC"

func TestPythonBcryptHashesVerify(t *testing.T) {
	if err := bcrypt.CompareHashAndPassword([]byte(pythonBcryptHash), []byte("correct horse battery")); err != nil {
		t.Fatalf("existing password hash must verify: %v", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(pythonBcryptHash), []byte("wrong")) == nil {
		t.Fatal("wrong password must not verify")
	}
}
