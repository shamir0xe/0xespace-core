package openrouter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shamir0xe/0xespace-core/internal/ai"
)

func serve(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New("sk-test", srv.URL, time.Second)
}

func TestComplete(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("Authorization = %q", got)
		}
		var body chatRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Model != "openai/gpt-4.1-mini" || body.MaxTokens != 100 || len(body.Messages) != 2 ||
			body.Messages[0].Role != ai.RoleSystem || body.Messages[1].Content != "hi" {
			t.Errorf("unexpected body: %+v", body)
		}
		_, _ = w.Write([]byte(`{
			"model": "openai/gpt-4.1-mini-2025-04-14",
			"choices": [{"message": {"role": "assistant", "content": "hello"}, "finish_reason": "stop"}],
			"usage": {"prompt_tokens": 12, "completion_tokens": 3, "total_tokens": 15, "cost": 0.0000096}
		}`))
	})
	got, err := c.Complete(context.Background(), ai.Request{
		Model:     "openai/gpt-4.1-mini",
		MaxTokens: 100,
		Messages:  []ai.Message{{Role: ai.RoleSystem, Content: "be brief"}, {Role: ai.RoleUser, Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := ai.Completion{
		Content: "hello", Model: "openai/gpt-4.1-mini-2025-04-14",
		Usage: ai.Usage{PromptTokens: 12, CompletionTokens: 3, CostUSD: 0.0000096},
	}
	if *got != want {
		t.Fatalf("got %+v, want %+v", *got, want)
	}
}

func TestJSONMode(t *testing.T) {
	var got map[string]any
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"choices": [{"message": {"content": "{}"}}]}`))
	})
	if _, err := c.Complete(context.Background(), ai.Request{Model: "m", JSON: true}); err != nil {
		t.Fatal(err)
	}
	if rf, _ := got["response_format"].(map[string]any); rf["type"] != "json_object" {
		t.Fatalf("response_format = %v", got["response_format"])
	}
	got = nil
	if _, err := c.Complete(context.Background(), ai.Request{Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["response_format"]; ok {
		t.Fatal("plain requests send no response_format")
	}
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"bad request", 400, `{"error": {"code": 400, "message": "context too long"}}`, ai.ErrRejected},
		{"bad key", 401, `{"error": {"code": 401, "message": "no auth"}}`, ai.ErrUnavailable},
		{"no credits", 402, `{"error": {"code": 402, "message": "insufficient credits"}}`, ai.ErrUnavailable},
		{"moderated", 403, `{"error": {"code": 403, "message": "flagged"}}`, ai.ErrRejected},
		{"rate limited", 429, `{"error": {"code": 429, "message": "slow down"}}`, ai.ErrBusy},
		{"provider down", 502, `<html>bad gateway</html>`, ai.ErrUnavailable},
		{"error with a 200", 200, `{"error": {"code": "server_error", "message": "upstream failed"}}`, ai.ErrUnavailable},
		{"no choices", 200, `{"choices": []}`, ai.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := c.Complete(context.Background(), ai.Request{Model: "m"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestTimeout(t *testing.T) {
	c := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	})
	c.http.Timeout = 50 * time.Millisecond
	if _, err := c.Complete(context.Background(), ai.Request{Model: "m"}); !errors.Is(err, ai.ErrTimeout) {
		t.Fatalf("got %v, want ErrTimeout", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	c.http.Timeout = time.Minute
	if _, err := c.Complete(ctx, ai.Request{Model: "m"}); !errors.Is(err, ai.ErrTimeout) {
		t.Fatalf("a context deadline is a timeout too, got %v", err)
	}
}
