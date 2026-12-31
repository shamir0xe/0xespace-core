package ai

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/httpx"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

// MaxQuestionRunes caps a question's length.
const MaxQuestionRunes = 2000

type Options struct {
	Model     string
	MaxTokens int
	// HistoryMessages is how many earlier messages of the session are sent along.
	HistoryMessages int
	// MaxCostPerUserUSD caps what a non-admin user can spend over all sessions; 0 = no cap.
	MaxCostPerUserUSD float64
	Timeout           time.Duration
}

type Handler struct {
	db       *gorm.DB
	repo     *Repository
	provider Provider
	tokenID  func(*gin.Context) string
	opts     Options
	now      func() time.Time
}

// NewHandler serves the AI routes. provider may be nil when none is configured:
// the chat then answers 503. tokenID returns the request's login session.
func NewHandler(db *gorm.DB, provider Provider, tokenID func(*gin.Context) string, opts Options) *Handler {
	return &Handler{db: db, repo: NewRepository(db), provider: provider, tokenID: tokenID, opts: opts, now: time.Now}
}

type Middlewares struct {
	Auth      gin.HandlerFunc // requires a logged-in user
	ChatLimit gin.HandlerFunc // limits questions per user
}

func (h *Handler) Register(rg *gin.RouterGroup, mw Middlewares) {
	rg.POST("/ai/chat", mw.Auth, mw.ChatLimit, h.chat)
	rg.GET("/ai/usage", mw.Auth, h.usage)
}

type sessionJSON struct {
	Requests         int     `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

type usageJSON struct {
	Session      sessionJSON `json:"session"`
	TotalCostUSD float64     `json:"total_cost_usd"`
	// LimitUSD is the user's cap over all sessions; null means no cap (admins).
	LimitUSD *float64 `json:"limit_usd"`
}

func (h *Handler) usageOf(ctx context.Context, u *user.User, s *SessionCost) (usageJSON, error) {
	total, err := h.repo.TotalCost(ctx, u.ID)
	if err != nil {
		return usageJSON{}, err
	}
	out := usageJSON{
		Session: sessionJSON{
			Requests: s.Requests, PromptTokens: s.PromptTokens, CompletionTokens: s.CompletionTokens, CostUSD: s.CostUSD,
		},
		TotalCostUSD: total,
	}
	if limit := h.limitFor(u); limit > 0 {
		out.LimitUSD = &limit
	}
	return out, nil
}

// limitFor is the user's spending cap; 0 means none. Admins have none.
func (h *Handler) limitFor(u *user.User) float64 {
	if u.IsAdmin {
		return 0
	}
	return h.opts.MaxCostPerUserUSD
}

func (h *Handler) usage(c *gin.Context) {
	ctx := c.Request.Context()
	u := user.Current(c)
	s, err := h.repo.Session(ctx, h.tokenID(c))
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out, err := h.usageOf(ctx, u, s)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) chat(c *gin.Context) {
	var req struct {
		Message string `json:"message" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	question := strings.TrimSpace(req.Message)
	if question == "" || utf8.RuneCountInString(question) > MaxQuestionRunes {
		httpx.Abort(c, httpx.NewError(http.StatusBadRequest, "validation_failed",
			"message must be 1 to 2000 characters"))
		return
	}
	if h.provider == nil {
		httpx.Abort(c, httpx.NewError(http.StatusServiceUnavailable, "ai_unavailable", "the AI is not configured"))
		return
	}
	ctx := c.Request.Context()
	u := user.Current(c)
	tokenID := h.tokenID(c)

	if limit := h.limitFor(u); limit > 0 {
		total, err := h.repo.TotalCost(ctx, u.ID)
		if err != nil {
			httpx.Abort(c, err)
			return
		}
		if total >= limit {
			httpx.Abort(c, httpx.NewError(http.StatusForbidden, "ai_budget_exceeded",
				"you have used up your AI budget"))
			return
		}
	}
	history, err := h.repo.History(ctx, tokenID, h.opts.HistoryMessages)
	if err != nil {
		httpx.Abort(c, err)
		return
	}

	// Models can take longer than the server's write timeout.
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(h.opts.Timeout + 10*time.Second))
	// The call isn't tied to the request: if the user gives up waiting, the
	// provider still charges, so the answer still has to be paid for and counted.
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.opts.Timeout)
	defer cancel()
	comp, err := h.provider.Complete(callCtx, Request{
		Model:     h.opts.Model,
		Messages:  Conversation(SystemPrompt(u, h.now()), history, question),
		MaxTokens: h.opts.MaxTokens,
	})
	if err != nil {
		_ = c.Error(err)
		httpx.Abort(c, toHTTP(err))
		return
	}

	model := comp.Model
	if model == "" {
		model = h.opts.Model
	}
	// Only a question whose answer was delivered becomes history.
	delivered := ctx.Err() == nil
	now := h.now().UTC()
	var session *SessionCost
	err = h.db.Transaction(func(tx *gorm.DB) error {
		repo := h.repo.WithTx(tx)
		var err error
		if session, err = repo.AddCost(callCtx, u.ID, tokenID, model, comp.Usage, now); err != nil {
			return err
		}
		if delivered {
			return repo.AddExchange(callCtx, u.ID, tokenID, question, comp.Content, now)
		}
		return nil
	})
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	if !delivered {
		return
	}
	out, err := h.usageOf(ctx, u, session)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"reply":    comp.Content,
		"model":    model,
		"cost_usd": comp.Usage.CostUSD,
		"usage":    out,
	})
}

func toHTTP(err error) error {
	switch {
	case errors.Is(err, ErrTimeout):
		return httpx.NewError(http.StatusGatewayTimeout, "ai_timeout", ErrTimeout.Error())
	case errors.Is(err, ErrRejected):
		return httpx.NewError(http.StatusUnprocessableEntity, "ai_rejected", ErrRejected.Error())
	case errors.Is(err, ErrBusy):
		return httpx.NewError(http.StatusServiceUnavailable, "ai_busy", ErrBusy.Error())
	case errors.Is(err, ErrUnavailable):
		return httpx.NewError(http.StatusServiceUnavailable, "ai_unavailable", ErrUnavailable.Error())
	}
	return err
}
