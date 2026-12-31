package ai

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/user"
)

var (
	ErrNotConfigured  = errors.New("the AI is not configured")
	ErrBudgetExceeded = errors.New("you have used up your AI budget")
)

// Service is how features use the AI: it checks the user's budget, calls the
// provider and adds the cost to the login session's row. The chat and the
// translator share it, and so share one budget.
type Service struct {
	repo     *Repository
	provider Provider
	opts     Options
	now      func() time.Time
}

// NewService wraps provider, which may be nil when none is configured.
func NewService(db *gorm.DB, provider Provider, opts Options) *Service {
	return &Service{repo: NewRepository(db), provider: provider, opts: opts, now: time.Now}
}

// limitFor is the user's spending cap; 0 means none. Admins have none.
func (s *Service) limitFor(u *user.User) float64 {
	if u.IsAdmin {
		return 0
	}
	return s.opts.MaxCostPerUserUSD
}

// Ready reports why the user can't ask now: ErrNotConfigured, ErrBudgetExceeded, or nil.
func (s *Service) Ready(ctx context.Context, u *user.User) error {
	if s.provider == nil {
		return ErrNotConfigured
	}
	if limit := s.limitFor(u); limit > 0 {
		total, err := s.repo.TotalCost(ctx, u.ID)
		if err != nil {
			return err
		}
		if total >= limit {
			return ErrBudgetExceeded
		}
	}
	return nil
}

// KeepOpen lets the response outlive the server's write timeout while the model thinks.
func (s *Service) KeepOpen(c *gin.Context) {
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(s.opts.Timeout + 10*time.Second))
}

// Complete asks the provider for u and counts the cost on the session's row.
// Model and MaxTokens default to the configured ones. The call isn't tied to
// ctx's cancellation: if the user gives up waiting, the provider still
// charges, so the answer is still paid for and counted.
func (s *Service) Complete(ctx context.Context, u *user.User, tokenID string, req Request) (*Completion, *SessionCost, error) {
	if err := s.Ready(ctx, u); err != nil {
		return nil, nil, err
	}
	if req.Model == "" {
		req.Model = s.opts.Model
	}
	if req.MaxTokens == 0 {
		req.MaxTokens = s.opts.MaxTokens
	}
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opts.Timeout)
	defer cancel()
	comp, err := s.provider.Complete(callCtx, req)
	if err != nil {
		return nil, nil, err
	}
	if comp.Model == "" {
		comp.Model = req.Model
	}
	session, err := s.repo.AddCost(callCtx, u.ID, tokenID, comp.Model, comp.Usage, s.now().UTC())
	if err != nil {
		return nil, nil, err
	}
	return comp, session, nil
}

type SessionJSON struct {
	Requests         int     `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

type UsageJSON struct {
	Session      SessionJSON `json:"session"`
	TotalCostUSD float64     `json:"total_cost_usd"`
	// LimitUSD is the user's cap over all sessions; null means no cap (admins).
	LimitUSD *float64 `json:"limit_usd"`
}

// Usage is the session's spending, the user's total and cap.
func (s *Service) Usage(ctx context.Context, u *user.User, session *SessionCost) (UsageJSON, error) {
	total, err := s.repo.TotalCost(ctx, u.ID)
	if err != nil {
		return UsageJSON{}, err
	}
	out := UsageJSON{
		Session: SessionJSON{
			Requests: session.Requests, PromptTokens: session.PromptTokens,
			CompletionTokens: session.CompletionTokens, CostUSD: session.CostUSD,
		},
		TotalCostUSD: total,
	}
	if limit := s.limitFor(u); limit > 0 {
		out.LimitUSD = &limit
	}
	return out, nil
}

// SessionUsage is Usage for the session as it is now.
func (s *Service) SessionUsage(ctx context.Context, u *user.User, tokenID string) (UsageJSON, error) {
	session, err := s.repo.Session(ctx, tokenID)
	if err != nil {
		return UsageJSON{}, err
	}
	return s.Usage(ctx, u, session)
}
