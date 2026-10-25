// Package rating stores 1-5 ratings of posts and comments (the polymorphic
// "ratings" table) and computes their aggregates.
package rating

import (
	"context"
	"errors"
	"time"

	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Type is the legacy enum ratingable_types.
type Type string

const (
	TypePost    Type = "post"
	TypeComment Type = "comment"

	MinValue = 1
	MaxValue = 5
)

var ErrInvalidValue = errors.New("rating must be between 1 and 5")

// Rating maps the existing "ratings" table.
type Rating struct {
	ID             string `gorm:"primaryKey"`
	Value          int
	UserID         string
	RatingableID   string
	RatingableType Type
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (Rating) TableName() string { return "ratings" }

// Stats is the aggregate rating of one item. Avg is nil when it has no ratings.
// Mine is the requesting user's rating, if any.
type Stats struct {
	Avg   *float64 `json:"rating_avg"`
	Count int64    `json:"rating_count"`
	Mine  *int     `json:"my_rating,omitempty"`
}

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) WithTx(tx *gorm.DB) *Repository { return &Repository{db: tx} }

// Set creates or replaces the user's rating of an item.
func (r *Repository) Set(ctx context.Context, userID string, t Type, itemID string, value int) error {
	if value < MinValue || value > MaxValue {
		return ErrInvalidValue
	}
	now := time.Now().UTC()
	row := Rating{
		ID: ulid.Make().String(), Value: value, UserID: userID,
		RatingableID: itemID, RatingableType: t, CreatedAt: now, UpdatedAt: now,
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "ratingable_type"}, {Name: "ratingable_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(&row).Error
}

// Delete removes the user's rating of an item; it is not an error if there is none.
func (r *Repository) Delete(ctx context.Context, userID string, t Type, itemID string) error {
	return r.db.WithContext(ctx).
		Delete(&Rating{}, "user_id = ? AND ratingable_type = ? AND ratingable_id = ?", userID, t, itemID).Error
}

// DeleteForItems removes every rating of the given items (used when they are deleted).
func (r *Repository) DeleteForItems(ctx context.Context, t Type, itemIDs []string) error {
	if len(itemIDs) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).
		Delete(&Rating{}, "ratingable_type = ? AND ratingable_id IN ?", t, itemIDs).Error
}

// StatsFor returns the stats of each item, including viewerID's own rating when
// viewerID is not empty. Items without ratings are present with a zero count.
func (r *Repository) StatsFor(ctx context.Context, t Type, itemIDs []string, viewerID string) (map[string]Stats, error) {
	out := make(map[string]Stats, len(itemIDs))
	if len(itemIDs) == 0 {
		return out, nil
	}
	for _, id := range itemIDs {
		out[id] = Stats{}
	}

	var rows []struct {
		RatingableID string
		Avg          float64
		Count        int64
	}
	err := r.db.WithContext(ctx).Model(&Rating{}).
		Select("ratingable_id, avg(value)::float8 AS avg, count(*) AS count").
		Where("ratingable_type = ? AND ratingable_id IN ?", t, itemIDs).
		Group("ratingable_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		avg := row.Avg
		out[row.RatingableID] = Stats{Avg: &avg, Count: row.Count}
	}

	if viewerID != "" {
		var mine []Rating
		err := r.db.WithContext(ctx).
			Where("user_id = ? AND ratingable_type = ? AND ratingable_id IN ?", viewerID, t, itemIDs).
			Find(&mine).Error
		if err != nil {
			return nil, err
		}
		for _, m := range mine {
			s := out[m.RatingableID]
			v := m.Value
			s.Mine = &v
			out[m.RatingableID] = s
		}
	}
	return out, nil
}
