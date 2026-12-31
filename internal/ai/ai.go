// Package ai is the facade over chat-completion providers (OpenRouter today),
// plus the chat endpoint that keeps each login session's history and cost.
package ai

import (
	"context"
	"errors"
)

// Roles of a chat message.
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Request struct {
	Model     string
	Messages  []Message
	MaxTokens int
	// JSON asks for a single JSON object as the answer (the prompt must describe it).
	JSON bool
}

type Usage struct {
	PromptTokens     int
	CompletionTokens int
	// CostUSD is what the provider charged for the request.
	CostUSD float64
}

type Completion struct {
	Content string
	// Model is the model that answered, as the provider names it.
	Model string
	Usage Usage
}

// Provider sends a conversation to a model and returns its answer.
type Provider interface {
	Complete(ctx context.Context, req Request) (*Completion, error)
}

// Errors a Provider returns, wrapped with details.
var (
	// ErrUnavailable: not configured, out of credits, or the provider is down.
	ErrUnavailable = errors.New("the AI provider is unavailable")
	ErrTimeout     = errors.New("the AI provider did not answer in time")
	// ErrRejected: the provider refused the request (e.g. too long, or moderated).
	ErrRejected = errors.New("the AI provider rejected the request")
	ErrBusy     = errors.New("the AI provider is busy, try again shortly")
)
