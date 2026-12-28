// Package post implements blog posts.
package post

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/comment"
	"github.com/shamir0xe/0xespace-core/internal/rating"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

const (
	maxTitleRunes   = 200
	maxContentBytes = 256 << 10
	excerptRunes    = 200
)

var (
	ErrNotFound       = errors.New("post not found")
	ErrInvalidTitle   = errors.New("title must be between 1 and 200 characters")
	ErrInvalidContent = errors.New("content must be non-empty and at most 256 KB")
)

// Post maps the existing "posts" table. IDs come from the posts_id_seq sequence.
type Post struct {
	ID        string `gorm:"primaryKey;default:nextval('posts_id_seq')::text"`
	UserID    string
	Author    user.User `gorm:"foreignKey:UserID"`
	Title     string
	Content   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (Post) TableName() string { return "posts" }

// Public is a full post as returned by the API.
type Public struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Content   string      `json:"content"`
	Author    user.Author `json:"author"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
	rating.Stats
}

// Summary is a post in a list: the content is cut down to an excerpt.
type Summary struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Excerpt   string      `json:"excerpt"`
	Author    user.Author `json:"author"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
	rating.Stats
}

func (p *Post) Public(stats rating.Stats) Public {
	return Public{
		ID: p.ID, Title: p.Title, Content: p.Content, Author: p.Author.Author(),
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, Stats: stats,
	}
}

// Summary expects Content to have been loaded as an excerpt (see Repository.List).
func (p *Post) Summary(stats rating.Stats) Summary {
	return Summary{
		ID: p.ID, Title: p.Title, Excerpt: p.Content, Author: p.Author.Author(),
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, Stats: stats,
	}
}

func normalizeTitle(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxTitleRunes {
		return "", ErrInvalidTitle
	}
	return s, nil
}

// Content is stored as-is (leading whitespace can matter in markdown).
func validateContent(s string) error {
	if strings.TrimSpace(s) == "" || len(s) > maxContentBytes {
		return ErrInvalidContent
	}
	return nil
}

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) WithTx(tx *gorm.DB) *Repository { return &Repository{db: tx} }

func (r *Repository) Create(ctx context.Context, p *Post) error {
	if err := r.db.WithContext(ctx).Omit("Author").Create(p).Error; err != nil {
		return err
	}
	return r.db.WithContext(ctx).First(&p.Author, "id = ?", p.UserID).Error
}

func (r *Repository) FindByID(ctx context.Context, id string) (*Post, error) {
	var p Post
	err := r.db.WithContext(ctx).Preload("Author").First(&p, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *Repository) Exists(ctx context.Context, id string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&Post{}).Where("id = ?", id).Limit(1).Count(&n).Error
	return n > 0, err
}

// List returns a page of posts, most recently updated first, with Content cut to an excerpt.
func (r *Repository) List(ctx context.Context, offset, limit int) ([]Post, int64, error) {
	var total int64
	if err := r.db.WithContext(ctx).Model(&Post{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []Post
	err := r.db.WithContext(ctx).
		Select("id, user_id, title, left(content, ?) AS content, created_at, updated_at", excerptRunes).
		Preload("Author").Order("updated_at DESC, id DESC").Offset(offset).Limit(limit).
		Find(&items).Error
	return items, total, err
}

func (r *Repository) Update(ctx context.Context, p *Post, fields map[string]any) error {
	return r.db.WithContext(ctx).Model(p).Omit("Author").Updates(fields).Error
}

// Delete removes a post with its comments and all their ratings; it must run
// inside a transaction (the schema has no cascading foreign keys for these).
func (r *Repository) Delete(ctx context.Context, id string) error {
	if err := comment.NewRepository(r.db).DeleteForPost(ctx, id); err != nil {
		return err
	}
	if err := rating.NewRepository(r.db).DeleteForItems(ctx, rating.TypePost, []string{id}); err != nil {
		return err
	}
	return r.db.WithContext(ctx).Delete(&Post{}, "id = ?", id).Error
}
