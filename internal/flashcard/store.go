package flashcard

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Card is one user's card; every query below is scoped to its owner.
type Card struct {
	ID             string `gorm:"primaryKey"`
	UserID         string
	Lang           string
	Term           string
	TermKey        string
	SourceLang     string
	SourceText     string
	Content        string `gorm:"type:jsonb"`
	State          string
	Step           int
	Ease           float64
	IntervalDays   int
	DueAt          time.Time
	Reps           int
	Lapses         int
	LastReviewedAt *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (Card) TableName() string { return "flashcards" }

func (c *Card) Sched() Sched {
	return Sched{
		State: c.State, Step: c.Step, Ease: c.Ease, IntervalDays: c.IntervalDays,
		Due: c.DueAt, Reps: c.Reps, Lapses: c.Lapses,
	}
}

func (c *Card) SetSched(s Sched) {
	c.State, c.Step, c.Ease, c.IntervalDays = s.State, s.Step, s.Ease, s.IntervalDays
	c.DueAt, c.Reps, c.Lapses = s.Due, s.Reps, s.Lapses
}

type Review struct {
	ID           string `gorm:"primaryKey"`
	CardID       string
	UserID       string
	Rating       int
	PrevState    string
	State        string
	IntervalDays int
	Ease         float64
	DueAt        time.Time
	ReviewedAt   time.Time
}

func (Review) TableName() string { return "flashcard_reviews" }

var ErrNotFound = errors.New("card not found")

// TermKey is how terms are compared: trimmed and lower-case.
func TermKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) WithTx(tx *gorm.DB) *Repository { return &Repository{db: tx} }

func first(q *gorm.DB) (*Card, error) {
	var c Card
	err := q.First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &c, err
}

// Find is the user's card of lang with this term, or the one made from
// translating this text from sourceLang.
func (r *Repository) Find(ctx context.Context, userID, lang, sourceLang, text string) (*Card, error) {
	key := TermKey(text)
	return first(r.db.WithContext(ctx).
		Where("user_id = ? AND lang = ?", userID, lang).
		Where("term_key = ? OR (source_lang = ? AND lower(source_text) = ?)", key, sourceLang, key).
		Order("created_at"))
}

// Create inserts the card unless the user already has its term; created says which.
func (r *Repository) Create(ctx context.Context, c *Card) (created bool, err error) {
	res := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(c)
	return res.RowsAffected == 1, res.Error
}

func (r *Repository) ByTerm(ctx context.Context, userID, lang, term string) (*Card, error) {
	return first(r.db.WithContext(ctx).Where("user_id = ? AND lang = ? AND term_key = ?", userID, lang, TermKey(term)))
}

// GetForUpdate locks the user's card for a review.
func (r *Repository) GetForUpdate(ctx context.Context, userID, id string) (*Card, error) {
	return first(r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND id = ?", userID, id))
}

// SaveReview stores the card's new schedule and logs the answer.
func (r *Repository) SaveReview(ctx context.Context, c *Card, prevState string, rating Rating, at time.Time) error {
	c.LastReviewedAt, c.UpdatedAt = &at, at
	if err := r.db.WithContext(ctx).Save(c).Error; err != nil {
		return err
	}
	return r.db.WithContext(ctx).Create(&Review{
		ID: ulid.Make().String(), CardID: c.ID, UserID: c.UserID, Rating: int(rating),
		PrevState: prevState, State: c.State, IntervalDays: c.IntervalDays, Ease: c.Ease,
		DueAt: c.DueAt, ReviewedAt: at,
	}).Error
}

func (r *Repository) List(ctx context.Context, userID string, offset, limit int) ([]Card, int64, error) {
	q := r.db.WithContext(ctx).Model(&Card{}).Where("user_id = ?", userID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []Card
	err := q.Order("created_at DESC, id DESC").Offset(offset).Limit(limit).Find(&out).Error
	return out, total, err
}

// DeleteTerm removes the user's cards with this term, in any language.
func (r *Repository) DeleteTerm(ctx context.Context, userID, term string) (int64, error) {
	res := r.db.WithContext(ctx).Where("user_id = ? AND term_key = ?", userID, TermKey(term)).Delete(&Card{})
	return res.RowsAffected, res.Error
}

// Queue says which of the user's cards are due.
type Queue struct {
	// LearnAhead shows learning cards a little early, as Anki does, rather than waiting.
	LearnAhead time.Duration
	NewPerDay  int
}

// Counts are the cards left to study now, as Anki shows them: new, learning, review.
type Counts struct {
	New      int64 `json:"new"`
	Learning int64 `json:"learning"`
	Review   int64 `json:"review"`
}

// Upcoming are the reviews scheduled for after today, which Counts leave out.
type Upcoming struct {
	Count int64 `json:"count"`
	// NextAt is when the first of them can be studied: the start of its day.
	NextAt *time.Time `json:"next_at"`
}

// dayStart is the start of now's day; the day is UTC.
func dayStart(now time.Time) time.Time { return now.UTC().Truncate(day) }

func (r *Repository) newLeft(ctx context.Context, userID string, q Queue, now time.Time) (int64, error) {
	var seen int64
	err := r.db.WithContext(ctx).Model(&Review{}).
		Where("user_id = ? AND prev_state = ? AND reviewed_at >= ?", userID, StateNew, dayStart(now)).
		Count(&seen).Error
	return max(0, int64(q.NewPerDay)-seen), err
}

// Upcoming counts the reviews that Next doesn't serve yet.
func (r *Repository) Upcoming(ctx context.Context, userID string, now time.Time) (Upcoming, error) {
	var row struct {
		Count int64
		DueAt *time.Time
	}
	err := r.db.WithContext(ctx).Model(&Card{}).
		Select("count(*) AS count, min(due_at) AS due_at").
		Where("user_id = ? AND state = ? AND due_at >= ?", userID, StateReview, dayStart(now).Add(day)).
		Scan(&row).Error
	up := Upcoming{Count: row.Count}
	if row.DueAt != nil {
		at := dayStart(*row.DueAt)
		up.NextAt = &at
	}
	return up, err
}

// Next is the card to study now (nil when there's none) and what's left.
// Order: learning cards that are due, reviews due today, new cards (up to the
// day's limit), then learning cards due within LearnAhead.
func (r *Repository) Next(ctx context.Context, userID string, q Queue, now time.Time) (*Card, Counts, error) {
	var counts Counts
	newLeft, err := r.newLeft(ctx, userID, q, now)
	if err != nil {
		return nil, counts, err
	}
	base := func() *gorm.DB { return r.db.WithContext(ctx).Model(&Card{}).Where("user_id = ?", userID) }
	learning := func() *gorm.DB {
		return base().Where("state IN ? AND due_at <= ?", []string{StateLearning, StateRelearning}, now.Add(q.LearnAhead))
	}
	reviews := func() *gorm.DB {
		return base().Where("state = ? AND due_at < ?", StateReview, dayStart(now).Add(day))
	}
	news := func() *gorm.DB { return base().Where("state = ?", StateNew) }

	if err := learning().Count(&counts.Learning).Error; err != nil {
		return nil, counts, err
	}
	if err := reviews().Count(&counts.Review).Error; err != nil {
		return nil, counts, err
	}
	if err := news().Count(&counts.New).Error; err != nil {
		return nil, counts, err
	}
	counts.New = min(counts.New, newLeft)

	for _, pick := range []func() *gorm.DB{
		func() *gorm.DB { return learning().Where("due_at <= ?", now).Order("due_at") },
		func() *gorm.DB { return reviews().Order("due_at") },
		func() *gorm.DB {
			if counts.New == 0 {
				return nil
			}
			return news().Order("created_at, id")
		},
		func() *gorm.DB { return learning().Order("due_at") },
	} {
		query := pick()
		if query == nil {
			continue
		}
		c, err := first(query)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		return c, counts, err
	}
	return nil, counts, nil
}
