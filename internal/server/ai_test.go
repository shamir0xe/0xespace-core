package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shamir0xe/0xespace-core/internal/ai"
)

// fakeAI answers "answer N" at a fixed cost and records what it was sent.
type fakeAI struct {
	mu      sync.Mutex
	reqs    []ai.Request
	cost    float64
	err     error
	started chan struct{} // closed when a request arrives, if set
	release chan struct{} // the answer waits for it, if set
	// reply makes the answer's content, if set; otherwise "answer N".
	reply func(n int, req ai.Request) string
}

func (f *fakeAI) Complete(ctx context.Context, req ai.Request) (*ai.Completion, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	n, cost, err := len(f.reqs), f.cost, f.err
	f.mu.Unlock()
	if f.started != nil {
		close(f.started)
	}
	if f.release != nil {
		<-f.release
	}
	if err != nil {
		return nil, err
	}
	content := fmt.Sprintf("answer %d", n)
	if f.reply != nil {
		content = f.reply(n, req)
	}
	return &ai.Completion{
		Content: content, Model: "test/model",
		Usage: ai.Usage{PromptTokens: 10, CompletionTokens: 5, CostUSD: cost},
	}, nil
}

func (f *fakeAI) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeAI) last(t *testing.T) ai.Request {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		t.Fatal("the provider got no request")
	}
	return f.reqs[len(f.reqs)-1]
}

func withAI(p ai.Provider) func(*Deps) { return func(d *Deps) { d.AI = p } }

func ask(t *testing.T, r http.Handler, question, token string) response {
	t.Helper()
	return do(t, r, http.MethodPost, "/api/v1/ai/chat", map[string]string{"message": question}, token)
}

func usage(res response) map[string]any {
	u, _ := res.Body["usage"].(map[string]any)
	return u
}

func session(res response) map[string]any {
	s, _ := usage(res)["session"].(map[string]any)
	return s
}

func roles(msgs []ai.Message) string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Role
	}
	return strings.Join(out, ",")
}

func TestAIChatHistoryAndSessionCosts(t *testing.T) {
	fake := &fakeAI{cost: 0.001}
	r, m, db := newTestEnvWith(t, 1000, 100, withAI(fake))
	alice := signUp(t, r, m, db, "alice.cooper", false)

	expect(t, ask(t, r, "hi", ""), 401, "anonymous")
	expect(t, ask(t, r, "   ", alice), 400, "blank question")
	expect(t, ask(t, r, strings.Repeat("a", ai.MaxQuestionRunes+1), alice), 400, "too long")

	res := expect(t, ask(t, r, "hi", alice), 200, "first question")
	if res.Body["reply"] != "answer 1" || res.Body["model"] != "test/model" || res.Body["cost_usd"] != 0.001 {
		t.Fatalf("unexpected reply: %v", res.Body)
	}
	if s := session(res); s["requests"] != float64(1) || s["cost_usd"] != 0.001 || s["prompt_tokens"] != float64(10) {
		t.Fatalf("unexpected session: %v", s)
	}
	if u := usage(res); u["total_cost_usd"] != 0.001 || u["limit_usd"] != 0.5 {
		t.Fatalf("unexpected usage: %v", u)
	}
	req := fake.last(t)
	if req.Model != "openai/gpt-4.1-mini" || req.MaxTokens != 800 || roles(req.Messages) != "system,user" {
		t.Fatalf("unexpected request: %+v", req)
	}
	system := req.Messages[0].Content
	if !strings.Contains(system, "@alice.cooper") || !strings.Contains(system, "role: member") ||
		strings.Contains(system, "@example.com") {
		t.Fatalf("the prompt must hold the profile but not the email:\n%s", system)
	}

	// The session's history comes along, oldest first.
	res = expect(t, ask(t, r, "again", alice), 200, "second question")
	req = fake.last(t)
	if roles(req.Messages) != "system,user,assistant,user" ||
		req.Messages[1].Content != "hi" || req.Messages[2].Content != "answer 1" || req.Messages[3].Content != "again" {
		t.Fatalf("unexpected history: %+v", req.Messages)
	}
	if s := session(res); s["requests"] != float64(2) || s["cost_usd"] != 0.002 {
		t.Fatalf("the session row must add up: %v", s)
	}

	// A new login is a new session: no history, its own row, the same user total.
	login := expect(t, do(t, r, http.MethodPost, "/api/v1/auth/login",
		map[string]string{"login": "alice.cooper", "password": "s3cret-pass"}, ""), 200, "login")
	second := login.Body["token"].(string)
	res = expect(t, ask(t, r, "new session", second), 200, "question in a new session")
	if roles(fake.last(t).Messages) != "system,user" {
		t.Fatalf("a new session starts without history: %+v", fake.last(t).Messages)
	}
	if s := session(res); s["requests"] != float64(1) {
		t.Fatalf("unexpected session: %v", s)
	}
	if total := usage(res)["total_cost_usd"].(float64); total < 0.0029 || total > 0.0031 {
		t.Fatalf("the total covers every session: %v", total)
	}
	if n := count(t, db, "ai_session_costs", "1 = 1"); n != 2 {
		t.Fatalf("want one cost row per session, got %d", n)
	}
	if n := count(t, db, "ai_messages", "1 = 1"); n != 6 {
		t.Fatalf("want 3 questions and 3 answers, got %d", n)
	}

	u := expect(t, do(t, r, http.MethodGet, "/api/v1/ai/usage", nil, alice), 200, "usage").Body
	if u["session"].(map[string]any)["requests"] != float64(2) {
		t.Fatalf("usage is per session: %v", u)
	}

	// Logging out deletes the token, not what it spent.
	expect(t, do(t, r, http.MethodPost, "/api/v1/auth/logout", nil, alice), 204, "logout")
	if n := count(t, db, "ai_session_costs", "1 = 1"); n != 2 {
		t.Fatalf("costs must outlive the session, got %d rows", n)
	}
}

func TestAIBudget(t *testing.T) {
	fake := &fakeAI{cost: 0.3}
	r, m, db := newTestEnvWith(t, 1000, 100, withAI(fake))
	bob := signUp(t, r, m, db, "bob.dylan1", false)
	admin := signUp(t, r, m, db, "carol.king1", true)

	expect(t, ask(t, r, "one", bob), 200, "under the cap")
	expect(t, ask(t, r, "two", bob), 200, "still under the cap") // 0.3 < 0.5 before asking
	res := ask(t, r, "three", bob)
	if res.Code != 403 || errCode(res) != "ai_budget_exceeded" {
		t.Fatalf("over the cap: %d %v", res.Code, res.Body)
	}
	if n := len(fake.reqs); n != 2 {
		t.Fatalf("a refused question must not reach the provider, got %d requests", n)
	}

	for i := 0; i < 4; i++ {
		res = expect(t, ask(t, r, "admin", admin), 200, "admins have no cap")
	}
	if usage(res)["limit_usd"] != nil {
		t.Fatalf("an admin's limit is null: %v", usage(res))
	}
}

func TestAIErrors(t *testing.T) {
	t.Run("not configured", func(t *testing.T) {
		r, m, db := newTestEnv(t, 1000, 100) // no fake and no API key
		token := signUp(t, r, m, db, "alice.cooper", false)
		res := ask(t, r, "hi", token)
		if res.Code != 503 || errCode(res) != "ai_unavailable" {
			t.Fatalf("got %d %v", res.Code, res.Body)
		}
	})
	t.Run("provider errors", func(t *testing.T) {
		fake := &fakeAI{}
		r, m, db := newTestEnvWith(t, 1000, 100, withAI(fake))
		token := signUp(t, r, m, db, "alice.cooper", false)
		for _, tc := range []struct {
			err    error
			status int
			code   string
		}{
			{fmt.Errorf("%w: slow", ai.ErrTimeout), 504, "ai_timeout"},
			{fmt.Errorf("%w: moderated", ai.ErrRejected), 422, "ai_rejected"},
			{fmt.Errorf("%w: 429", ai.ErrBusy), 503, "ai_busy"},
			{fmt.Errorf("%w: no credits", ai.ErrUnavailable), 503, "ai_unavailable"},
		} {
			fake.err = tc.err
			if res := ask(t, r, "hi", token); res.Code != tc.status || errCode(res) != tc.code {
				t.Fatalf("%v: got %d %v", tc.err, res.Code, res.Body)
			}
		}
		if n := count(t, db, "ai_session_costs", "1 = 1") + count(t, db, "ai_messages", "1 = 1"); n != 0 {
			t.Fatalf("failed questions store nothing, got %d rows", n)
		}
	})
}

// A user who stops waiting (Ctrl+C) still pays: the cost is counted, but the
// unseen answer doesn't become history.
func TestAICancelledQuestionIsStillCounted(t *testing.T) {
	fake := &fakeAI{cost: 0.01, started: make(chan struct{}), release: make(chan struct{})}
	r, m, db := newTestEnvWith(t, 1000, 100, withAI(fake))
	token := signUp(t, r, m, db, "alice.cooper", false)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/ai/chat", bytes.NewBufferString(`{"message":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-fake.started
	cancel()
	close(fake.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not return")
	}
	if n := count(t, db, "ai_session_costs", "requests = 1"); n != 1 {
		t.Fatalf("the cost must be counted, got %d rows", n)
	}
	if n := count(t, db, "ai_messages", "1 = 1"); n != 0 {
		t.Fatalf("an unseen answer is not history, got %d messages", n)
	}
}
