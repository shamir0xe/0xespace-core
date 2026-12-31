package ai

import (
	"strings"
	"testing"
	"time"

	"github.com/shamir0xe/0xespace-core/internal/user"
)

func TestSystemPrompt(t *testing.T) {
	name := "  Alice Cooper "
	phone := "+1 555 0100"
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	u := &user.User{
		Username: "alice.cooper", Name: &name, Email: "alice@example.com", Phone: &phone,
		CreatedAt: time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC),
	}
	got := SystemPrompt(u, now)
	for _, want := range []string{"username: @alice.cooper", "name: Alice Cooper", "role: member",
		"member since: 2025-03-04", "Today is Thursday, 2026-12-31."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, private := range []string{"alice@example.com", "555"} {
		if strings.Contains(got, private) {
			t.Errorf("the prompt goes to a third party and must not hold %q", private)
		}
	}

	u.Name, u.IsAdmin = nil, true
	got = SystemPrompt(u, now)
	if !strings.Contains(got, "name: not given") || !strings.Contains(got, "role: admin") {
		t.Errorf("unexpected prompt:\n%s", got)
	}
}

func TestConversation(t *testing.T) {
	got := Conversation("sys", []ChatMessage{
		{Role: RoleUser, Content: "q1"}, {Role: RoleAssistant, Content: "a1"},
	}, "q2")
	want := []Message{{RoleSystem, "sys"}, {RoleUser, "q1"}, {RoleAssistant, "a1"}, {RoleUser, "q2"}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("message %d: got %v, want %v", i, got[i], want[i])
		}
	}
}
