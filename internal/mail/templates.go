package mail

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
)

//go:embed templates/*.html
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.html"))

// CodeData fills templates/code.html, the email that carries a one-time code.
type CodeData struct {
	Username        string
	Code            string
	UserID          string
	UnsubscribeHash string
}

type codeView struct {
	CodeData
	Title   string
	Heading string
}

func VerificationEmail(to string, data CodeData) (Message, error) {
	return codeEmail(to, "Verification Code", "Your verification code is:", data)
}

func PasswordResetEmail(to string, data CodeData) (Message, error) {
	return codeEmail(to, "Password Reset Code", "Your password reset code is:", data)
}

func codeEmail(to, subject, heading string, data CodeData) (Message, error) {
	body, err := render("code.html", codeView{CodeData: data, Title: subject, Heading: heading})
	if err != nil {
		return Message{}, err
	}
	return Message{To: to, Subject: subject, HTML: body}, nil
}

func render(name string, data any) (string, error) {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("render %s: %w", name, err)
	}
	return buf.String(), nil
}
