package ai

import (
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
	svc     *Service
	repo    *Repository
	tokenID func(*gin.Context) string
	opts    Options
	now     func() time.Time
}

// NewHandler serves the chat routes on svc. tokenID returns the request's login session.
func NewHandler(db *gorm.DB, svc *Service, tokenID func(*gin.Context) string, opts Options) *Handler {
	return &Handler{svc: svc, repo: NewRepository(db), tokenID: tokenID, opts: opts, now: time.Now}
}

type Middlewares struct {
	Auth      gin.HandlerFunc // requires a logged-in user
	ChatLimit gin.HandlerFunc // limits questions per user
}

func (h *Handler) Register(rg *gin.RouterGroup, mw Middlewares) {
	rg.POST("/ai/chat", mw.Auth, mw.ChatLimit, h.chat)
	rg.GET("/ai/usage", mw.Auth, h.usage)
}

func (h *Handler) usage(c *gin.Context) {
	out, err := h.svc.SessionUsage(c.Request.Context(), user.Current(c), h.tokenID(c))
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
	ctx := c.Request.Context()
	u := user.Current(c)
	tokenID := h.tokenID(c)
	// Fail fast, before reading the history.
	if err := h.svc.Ready(ctx, u); err != nil {
		httpx.Abort(c, ToHTTP(err))
		return
	}
	history, err := h.repo.History(ctx, tokenID, h.opts.HistoryMessages)
	if err != nil {
		httpx.Abort(c, err)
		return
	}

	h.svc.KeepOpen(c)
	comp, session, err := h.svc.Complete(ctx, u, tokenID, Request{
		Messages: Conversation(SystemPrompt(u, h.now()), history, question),
	})
	if err != nil {
		_ = c.Error(err)
		httpx.Abort(c, ToHTTP(err))
		return
	}
	// Only a question whose answer was delivered becomes history.
	if ctx.Err() != nil {
		return
	}
	if err := h.repo.AddExchange(ctx, u.ID, tokenID, question, comp.Content, h.now().UTC()); err != nil {
		httpx.Abort(c, err)
		return
	}
	out, err := h.svc.Usage(ctx, u, session)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"reply":    comp.Content,
		"model":    comp.Model,
		"cost_usd": comp.Usage.CostUSD,
		"usage":    out,
	})
}

// ToHTTP maps the AI's errors to API errors; others pass through.
func ToHTTP(err error) error {
	switch {
	case errors.Is(err, ErrNotConfigured):
		return httpx.NewError(http.StatusServiceUnavailable, "ai_unavailable", ErrNotConfigured.Error())
	case errors.Is(err, ErrBudgetExceeded):
		return httpx.NewError(http.StatusForbidden, "ai_budget_exceeded", ErrBudgetExceeded.Error())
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
