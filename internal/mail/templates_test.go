package mail

import (
	"strings"
	"testing"
)

func TestVerificationEmail(t *testing.T) {
	msg, err := VerificationEmail("jane@example.com", VerificationData{
		Username:        "jane<script>",
		Code:            "12345",
		UserID:          "01HXYZ",
		UnsubscribeHash: "abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.To != "jane@example.com" || msg.Subject == "" {
		t.Fatalf("unexpected message header: %+v", msg)
	}
	for _, want := range []string{"12345", "user_id=01HXYZ", "validating_hash=abc", "jane&lt;script&gt;"} {
		if !strings.Contains(msg.HTML, want) {
			t.Errorf("body does not contain %q", want)
		}
	}
	if strings.Contains(msg.HTML, "<script>") {
		t.Error("username was not HTML-escaped")
	}
}
