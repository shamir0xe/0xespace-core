package mail

import (
	"strings"
	"testing"
)

func TestCodeEmails(t *testing.T) {
	data := CodeData{
		Username:        "jane<script>",
		Code:            "123456",
		UserID:          "01HXYZ",
		UnsubscribeHash: "abc",
	}
	for _, tc := range []struct {
		name    string
		build   func(string, CodeData) (Message, error)
		subject string
		heading string
	}{
		{"verification", VerificationEmail, "Verification Code", "Your verification code is:"},
		{"password reset", PasswordResetEmail, "Password Reset Code", "Your password reset code is:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := tc.build("jane@example.com", data)
			if err != nil {
				t.Fatal(err)
			}
			if msg.To != "jane@example.com" || msg.Subject != tc.subject {
				t.Fatalf("unexpected message header: %+v", msg)
			}
			for _, want := range []string{
				"123456", "user_id=01HXYZ", "validating_hash=abc", "jane&lt;script&gt;",
				tc.heading, "<title>" + tc.subject + "</title>",
			} {
				if !strings.Contains(msg.HTML, want) {
					t.Errorf("body does not contain %q", want)
				}
			}
			if strings.Contains(msg.HTML, "<script>") {
				t.Error("username was not HTML-escaped")
			}
		})
	}
}
