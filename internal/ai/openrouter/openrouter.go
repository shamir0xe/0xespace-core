// Package openrouter is an ai.Provider for https://openrouter.ai, which serves
// many vendors' models behind one OpenAI-style chat completions API.
package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shamir0xe/0xespace-core/internal/ai"
)

// DefaultBaseURL is OpenRouter's API root.
const DefaultBaseURL = "https://openrouter.ai/api/v1"

// maxResponseBytes caps the response read; a reply is limited by max_tokens anyway.
const maxResponseBytes = 4 << 20

type Client struct {
	apiKey  string
	baseURL string
	http    *http.Client
}

// New returns a client sending requests with apiKey; baseURL defaults to DefaultBaseURL.
func New(apiKey, baseURL string, timeout time.Duration) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: timeout},
	}
}

type responseFormat struct {
	Type string `json:"type"`
}

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []ai.Message    `json:"messages"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type apiError struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		Cost             float64 `json:"cost"` // in credits: 1 credit = 1 USD
	} `json:"usage"`
	// Set instead of choices when the request fails, sometimes with a 200.
	Error *apiError `json:"error"`
}

func (c *Client) Complete(ctx context.Context, req ai.Request) (*ai.Completion, error) {
	cr := chatRequest{Model: req.Model, Messages: req.Messages, MaxTokens: req.MaxTokens}
	if req.JSON {
		cr.ResponseFormat = &responseFormat{Type: "json_object"}
	}
	body, err := json.Marshal(cr)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Title", "0xespace")

	res, err := c.http.Do(httpReq)
	if err != nil {
		var timeout interface{ Timeout() bool }
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
			return nil, fmt.Errorf("%w: %w", ai.ErrTimeout, err)
		}
		return nil, fmt.Errorf("%w: %w", ai.ErrUnavailable, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %w", ai.ErrUnavailable, err)
	}

	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		if res.StatusCode >= 300 {
			return nil, statusError(res.StatusCode, strings.TrimSpace(string(raw)))
		}
		return nil, fmt.Errorf("%w: decode response: %w", ai.ErrUnavailable, err)
	}
	if res.StatusCode >= 300 || out.Error != nil {
		msg := ""
		if out.Error != nil {
			msg = out.Error.Message
		}
		return nil, statusError(res.StatusCode, msg)
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("%w: no choices in the response", ai.ErrUnavailable)
	}
	return &ai.Completion{
		Content: out.Choices[0].Message.Content,
		Model:   out.Model,
		Usage: ai.Usage{
			PromptTokens:     out.Usage.PromptTokens,
			CompletionTokens: out.Usage.CompletionTokens,
			CostUSD:          out.Usage.Cost,
		},
	}, nil
}

// statusError maps OpenRouter's status codes to the facade's errors.
func statusError(status int, msg string) error {
	detail := fmt.Sprintf("openrouter status %d: %s", status, msg)
	switch status {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusRequestEntityTooLarge:
		// 403 is OpenRouter's moderation refusal.
		return fmt.Errorf("%w: %s", ai.ErrRejected, detail)
	case http.StatusRequestTimeout:
		return fmt.Errorf("%w: %s", ai.ErrTimeout, detail)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: %s", ai.ErrBusy, detail)
	default:
		// 401 bad key, 402 out of credits, 5xx: the site owner has to act.
		return fmt.Errorf("%w: %s", ai.ErrUnavailable, detail)
	}
}
