// Package comment implements comments on posts.
package comment

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xe-space-api/internal/rating"
	"github.com/shamir0xe/0xe-space-api/internal/user"
)

const maxContentRunes = 5000

var (
	ErrNotFound       = errors.New("comment not found")
	ErrInvalidContent = errors.New("comment must be between 1 and 5000 characters")
)

// Comment maps the existing "comments" table.
type Comment struct {
	ID        string `gorm:"primaryKey"`
	Content   string
	UserID    string
	User      user.User `gorm:"foreignKey:UserID"`
	PostID    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (Comment) TableName() string { return "comments" }

func (c *Comment) BeforeCreate(*gorm.DB) error {
	if c.ID == "" {
		c.ID = ulid.Make().String()
	}
	return nil
}

// Public is the comment representation returned by the API.
type Public struct {
	ID        string      `json:"id"`
	PostID    string      `json:"post_id"`
	Content   string      `json:"content"`
	Author    user.Author `json:"author"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
	rating.Stats
}

func (c *Comment) Public(stats rating.Stats) Public {
	return Public{
		ID: c.ID, PostID: c.PostID, Content: c.Content, Author: c.User.Author(),
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, Stats: stats,
	}
}

func normalizeContent(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxContentRunes {
		return "", ErrInvalidContent
	}
	return s, nil
}

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) WithTx(tx *gorm.DB) *Repository { return &Repository{db: tx} }

func (r *Repository) Create(ctx context.Context, c *Comment) error {
	if err := r.db.WithContext(ctx).Omit("User").Create(c).Error; err != nil {
		return err
	}
	return r.db.WithContext(ctx).First(&c.User, "id = ?", c.UserID).Error
}

func (r *Repository) FindByID(ctx context.Context, id string) (*Comment, error) {
	var c Comment
	err := r.db.WithContext(ctx).Preload("User").First(&c, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *Repository) Exists(ctx context.Context, id string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&Comment{}).Where("id = ?", id).Limit(1).Count(&n).Error
	return n > 0, err
}

// ListForPost returns a page of a post's comments, oldest first.
func (r *Repository) ListForPost(ctx context.Context, postID string, offset, limit int) ([]Comment, int64, error) {
	db := r.db.WithContext(ctx).Model(&Comment{}).Where("post_id = ?", postID)
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []Comment
	err := db.Preload("User").Order("created_at ASC, id ASC").Offset(offset).Limit(limit).Find(&items).Error
	return items, total, err
}

func (r *Repository) UpdateContent(ctx context.Context, c *Comment, content string) error {
	return r.db.WithContext(ctx).Model(c).Omit("User").Update("content", content).Error
}

// Delete removes a comment and its ratings; it must run inside a transaction.
func (r *Repository) Delete(ctx context.Context, id string) error {
	if err := rating.NewRepository(r.db).DeleteForItems(ctx, rating.TypeComment, []string{id}); err != nil {
		return err
	}
	return r.db.WithContext(ctx).Delete(&Comment{}, "id = ?", id).Error
}

// DeleteForPost removes all comments of a post and their ratings; it must run
// inside a transaction.
func (r *Repository) DeleteForPost(ctx context.Context, postID string) error {
	var ids []string
	if err := r.db.WithContext(ctx).Model(&Comment{}).Where("post_id = ?", postID).Pluck("id", &ids).Error; err != nil {
		return err
	}
	if err := rating.NewRepository(r.db).DeleteForItems(ctx, rating.TypeComment, ids); err != nil {
		return err
	}
	return r.db.WithContext(ctx).Delete(&Comment{}, "post_id = ?", postID).Error
}
