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

type VerificationData struct {
	Username        string
	Code            string
	UserID          string
	UnsubscribeHash string
}

func VerificationEmail(to string, data VerificationData) (Message, error) {
	body, err := render("verification.html", data)
	if err != nil {
		return Message{}, err
	}
	return Message{To: to, Subject: "Verification Code", HTML: body}, nil
}

func render(name string, data any) (string, error) {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("render %s: %w", name, err)
	}
	return buf.String(), nil
}
