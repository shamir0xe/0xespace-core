package ai

import (
	"strings"
	"text/template"
	"time"

	"github.com/shamir0xe/0xespace-core/internal/user"
)

// The system prompt. Only what the user shows on the site goes in: no email or
// phone, since this text is sent to a third party.
var systemPrompt = template.Must(template.New("system").Parse(strings.TrimSpace(`
You are the assistant of 0xespace, shamir0xe's personal website, which looks and works like a terminal.
Your answers are printed in that terminal: keep them short, in plain text (no Markdown tables or headings), with short lines.
If you don't know something, say so instead of guessing.

You are talking to this user:
- username: @{{.Username}}
- name: {{if .Name}}{{.Name}}{{else}}not given{{end}}
- role: {{if .IsAdmin}}admin (the site's owner){{else}}member{{end}}
- member since: {{.MemberSince}}

Today is {{.Today}}.
`)))

type promptUser struct {
	Username    string
	Name        string
	IsAdmin     bool
	MemberSince string
	Today       string
}

// SystemPrompt fills the template with u's profile.
func SystemPrompt(u *user.User, now time.Time) string {
	p := promptUser{
		Username:    u.Username,
		IsAdmin:     u.IsAdmin,
		MemberSince: u.CreatedAt.UTC().Format("2006-01-02"),
		Today:       now.UTC().Format("Monday, 2006-01-02"),
	}
	if u.Name != nil {
		p.Name = strings.TrimSpace(*u.Name)
	}
	var b strings.Builder
	// The template and its data are fixed, so executing can't fail.
	_ = systemPrompt.Execute(&b, p)
	return b.String()
}

// Conversation is the system prompt, the session's history, then the question.
func Conversation(system string, history []ChatMessage, question string) []Message {
	msgs := make([]Message, 0, len(history)+2)
	msgs = append(msgs, Message{Role: RoleSystem, Content: system})
	for _, m := range history {
		msgs = append(msgs, Message{Role: m.Role, Content: m.Content})
	}
	return append(msgs, Message{Role: RoleUser, Content: question})
}
