package ai

import (
	"context"
	"time"

	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"
)

// SessionCost is what one login session (auth token) spent on the AI.
// TokenID is not a foreign key: tokens are deleted on logout or expiry, and
// the cost history has to outlive them.
type SessionCost struct {
	ID               string `gorm:"primaryKey"`
	UserID           string
	TokenID          string
	Model            string
	Requests         int
	PromptTokens     int64
	CompletionTokens int64
	CostUSD          float64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (SessionCost) TableName() string { return "ai_session_costs" }

// ChatMessage is a question or an answer of a session's conversation.
type ChatMessage struct {
	ID        string `gorm:"primaryKey"`
	UserID    string
	TokenID   string
	Role      string
	Content   string
	CreatedAt time.Time
}

func (ChatMessage) TableName() string { return "ai_messages" }

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) WithTx(tx *gorm.DB) *Repository { return &Repository{db: tx} }

// History returns the session's last limit messages, oldest first.
func (r *Repository) History(ctx context.Context, tokenID string, limit int) ([]ChatMessage, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []ChatMessage
	err := r.db.WithContext(ctx).Where("token_id = ?", tokenID).
		Order("id DESC").Limit(limit).Find(&out).Error
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, err
}

// AddExchange stores a question and its answer.
func (r *Repository) AddExchange(ctx context.Context, userID, tokenID, question, answer string, at time.Time) error {
	msgs := []ChatMessage{
		{ID: ulid.Make().String(), UserID: userID, TokenID: tokenID, Role: RoleUser, Content: question, CreatedAt: at},
		{ID: ulid.Make().String(), UserID: userID, TokenID: tokenID, Role: RoleAssistant, Content: answer, CreatedAt: at},
	}
	return r.db.WithContext(ctx).Create(&msgs).Error
}

// AddCost creates the session's row on its first request and adds to it afterwards.
func (r *Repository) AddCost(ctx context.Context, userID, tokenID, model string, u Usage, at time.Time) (*SessionCost, error) {
	err := r.db.WithContext(ctx).Exec(`
		INSERT INTO ai_session_costs
			(id, user_id, token_id, model, requests, prompt_tokens, completion_tokens, cost_usd, created_at, updated_at)
		VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?)
		ON CONFLICT (token_id) DO UPDATE SET
			model             = EXCLUDED.model,
			requests          = ai_session_costs.requests + 1,
			prompt_tokens     = ai_session_costs.prompt_tokens + EXCLUDED.prompt_tokens,
			completion_tokens = ai_session_costs.completion_tokens + EXCLUDED.completion_tokens,
			cost_usd          = ai_session_costs.cost_usd + EXCLUDED.cost_usd,
			updated_at        = EXCLUDED.updated_at`,
		ulid.Make().String(), userID, tokenID, model, u.PromptTokens, u.CompletionTokens, u.CostUSD, at, at,
	).Error
	if err != nil {
		return nil, err
	}
	return r.Session(ctx, tokenID)
}

// Session returns the session's totals, or an empty row before its first request.
func (r *Repository) Session(ctx context.Context, tokenID string) (*SessionCost, error) {
	var s SessionCost
	err := r.db.WithContext(ctx).Where("token_id = ?", tokenID).Limit(1).Find(&s).Error
	return &s, err
}

// TotalCost is what the user spent over all their sessions.
func (r *Repository) TotalCost(ctx context.Context, userID string) (float64, error) {
	var total float64
	err := r.db.WithContext(ctx).Model(&SessionCost{}).Where("user_id = ?", userID).
		Select("COALESCE(SUM(cost_usd), 0)").Scan(&total).Error
	return total, err
}
