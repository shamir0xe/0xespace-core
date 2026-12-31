package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/config"
	"github.com/shamir0xe/0xespace-core/internal/mail"
	"github.com/shamir0xe/0xespace-core/internal/testutil"
)

type captureMailer struct {
	mu   sync.Mutex
	last mail.Message
}

func (m *captureMailer) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = msg
	return nil
}

var codeRe = regexp.MustCompile(`>\s*(\d{6})\s*</div>`)

func (m *captureMailer) code(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	match := codeRe.FindStringSubmatch(m.last.HTML)
	if match == nil {
		t.Fatal("no code in the last email")
	}
	return match[1]
}

func newTestRouter(t *testing.T, rateLimit int) (*gin.Engine, *captureMailer) {
	t.Helper()
	r, m, _ := newTestEnv(t, rateLimit, 100)
	return r, m
}

func newTestEnv(t *testing.T, rateLimit, commentLimit int) (*gin.Engine, *captureMailer, *gorm.DB) {
	t.Helper()
	return newTestEnvWith(t, rateLimit, commentLimit, nil)
}

// newTestEnvWith lets a test change the dependencies (e.g. a fake AI) before the router is built.
func newTestEnvWith(t *testing.T, rateLimit, commentLimit int, change func(*Deps)) (*gin.Engine, *captureMailer, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	m := &captureMailer{}
	cfg := config.Config{
		Env: config.EnvDevelopment,
		Auth: config.Auth{
			TokenIdleTTL: 3 * time.Hour, TokenMaxTTL: 720 * time.Hour, TokenTouchInterval: time.Minute,
			CodeTTL: 15 * time.Minute, CodeMaxAttempts: 5, CodeResendCooldown: time.Minute, CodeMaxPerHour: 5,
			RateLimitPerMinute: rateLimit, BcryptCost: 4,
		},
		Blog:  config.Blog{CommentRateLimitPerMinute: commentLimit},
		Lobby: config.Lobby{MessageRateLimitPerMinute: 1000},
		AI: config.AI{
			Provider: "openrouter", Model: "openai/gpt-4.1-mini", Timeout: 5 * time.Second, MaxTokens: 800,
			HistoryMessages: 20, MaxCostPerUserUSD: 0.5, RateLimitPerMinute: 1000,
		},
		Cards: config.Cards{NewPerDay: 20},
	}
	db := testutil.DB(t)
	deps := Deps{
		Config: cfg,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		DB:     db,
		Mailer: m,
	}
	if change != nil {
		change(&deps)
	}
	r, err := NewRouter(deps)
	if err != nil {
		t.Fatal(err)
	}
	return r, m, db
}

type response struct {
	Code int
	Body map[string]any
}

func do(t *testing.T, r http.Handler, method, path string, body any, token string) response {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(context.Background(), method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	res := response{Code: w.Code}
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &res.Body); err != nil {
			t.Fatalf("%s %s: invalid JSON %q", method, path, w.Body.String())
		}
	}
	return res
}

func errCode(r response) string {
	e, _ := r.Body["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func TestAuthFlowOverHTTP(t *testing.T) {
	r, m := newTestRouter(t, 100)

	res := do(t, r, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": "jane.doe1", "email": "jane@example.com", "password": "s3cret-pass",
	}, "")
	if res.Code != http.StatusCreated || res.Body["verification_email_sent"] != true {
		t.Fatalf("register: %d %v", res.Code, res.Body)
	}
	if u := res.Body["user"].(map[string]any); u["password"] != nil || u["username"] != "jane.doe1" {
		t.Fatalf("register must return the public user only: %v", u)
	}

	res = do(t, r, http.MethodPost, "/api/v1/auth/login", map[string]string{"login": "jane.doe1", "password": "s3cret-pass"}, "")
	if res.Code != http.StatusForbidden || errCode(res) != "email_not_verified" {
		t.Fatalf("login before verify: %d %v", res.Code, res.Body)
	}

	res = do(t, r, http.MethodPost, "/api/v1/auth/verify-email", map[string]string{"login": "jane@example.com", "code": m.code(t)}, "")
	if res.Code != http.StatusOK || res.Body["token_type"] != "Bearer" || res.Body["token"] == "" {
		t.Fatalf("verify: %d %v", res.Code, res.Body)
	}
	token := res.Body["token"].(string)

	res = do(t, r, http.MethodGet, "/api/v1/users/me", nil, token)
	if res.Code != http.StatusOK || res.Body["username"] != "jane.doe1" || res.Body["is_email_confirmed"] != true {
		t.Fatalf("me: %d %v", res.Code, res.Body)
	}

	if res = do(t, r, http.MethodPost, "/api/v1/auth/logout", nil, token); res.Code != http.StatusNoContent {
		t.Fatalf("logout: %d %v", res.Code, res.Body)
	}
	if res = do(t, r, http.MethodGet, "/api/v1/users/me", nil, token); res.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout: %d %v", res.Code, res.Body)
	}

	res = do(t, r, http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"email": "jane@example.com"}, "")
	if res.Code != http.StatusAccepted {
		t.Fatalf("forgot: %d %v", res.Code, res.Body)
	}
	res = do(t, r, http.MethodPost, "/api/v1/auth/password/reset", map[string]string{
		"email": "jane@example.com", "code": m.code(t), "password": "brand-new-pass",
	}, "")
	if res.Code != http.StatusNoContent {
		t.Fatalf("reset: %d %v", res.Code, res.Body)
	}
	res = do(t, r, http.MethodPost, "/api/v1/auth/login", map[string]string{"login": "JANE@example.com", "password": "brand-new-pass"}, "")
	if res.Code != http.StatusOK {
		t.Fatalf("login with new password: %d %v", res.Code, res.Body)
	}
}

func TestErrorResponses(t *testing.T) {
	r, _ := newTestRouter(t, 100)

	cases := []struct {
		name, method, path string
		body               any
		token              string
		status             int
		code               string
	}{
		{"missing fields", http.MethodPost, "/api/v1/auth/login", map[string]string{"login": "x"}, "", 400, "invalid_request"},
		{"bad credentials", http.MethodPost, "/api/v1/auth/login", map[string]string{"login": "nobody123", "password": "whatever1"}, "", 401, "invalid_credentials"},
		{"validation", http.MethodPost, "/api/v1/auth/register", map[string]string{"username": "x", "email": "a@b.co", "password": "s3cret-pass"}, "", 400, "validation_failed"},
		{"no token", http.MethodGet, "/api/v1/users/me", nil, "", 401, "unauthorized"},
		{"bad token", http.MethodGet, "/api/v1/users/me", nil, "nope", 401, "unauthorized"},
		{"unknown route", http.MethodGet, "/api/v1/nope", nil, "", 404, "not_found"},
		{"resend unknown", http.MethodPost, "/api/v1/auth/resend-code", map[string]string{"email": "ghost@example.com"}, "", 202, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := do(t, r, c.method, c.path, c.body, c.token)
			if res.Code != c.status || errCode(res) != c.code {
				t.Fatalf("got %d %v, want %d %q", res.Code, res.Body, c.status, c.code)
			}
		})
	}

	res := do(t, r, http.MethodPost, "/api/v1/auth/login", map[string]string{"login": "x"}, "")
	if msg := res.Body["error"].(map[string]any)["message"]; msg != "password is required" {
		t.Fatalf("validation messages should use JSON field names, got %q", msg)
	}
}

func TestAuthRateLimit(t *testing.T) {
	r, _ := newTestRouter(t, 3)
	body := map[string]string{"login": "nobody123", "password": "whatever1"}
	for i := range 3 {
		if res := do(t, r, http.MethodPost, "/api/v1/auth/login", body, ""); res.Code != http.StatusUnauthorized {
			t.Fatalf("request %d: %d", i+1, res.Code)
		}
	}
	if res := do(t, r, http.MethodPost, "/api/v1/auth/login", body, ""); res.Code != http.StatusTooManyRequests || errCode(res) != "rate_limited" {
		t.Fatalf("4th request: %d %v", res.Code, res.Body)
	}
}
