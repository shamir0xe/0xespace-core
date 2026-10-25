// Package user holds the user model, its repository and the /users endpoints.
package user

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"
)

var (
	ErrNotFound   = errors.New("user not found")
	ErrDuplicated = errors.New("username or email already exists")
)

// User maps the existing "users" table.
type User struct {
	ID               string `gorm:"primaryKey"`
	Username         string
	Password         []byte
	Name             *string
	Email            string
	Phone            *string
	IsAdmin          bool
	IsEmailConfirmed bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (User) TableName() string { return "users" }

func (u *User) BeforeCreate(*gorm.DB) error {
	if u.ID == "" {
		u.ID = ulid.Make().String()
	}
	return nil
}

// Public is the user representation returned by the API.
type Public struct {
	ID               string    `json:"id"`
	Username         string    `json:"username"`
	Name             *string   `json:"name"`
	Email            string    `json:"email"`
	Phone            *string   `json:"phone"`
	IsAdmin          bool      `json:"is_admin"`
	IsEmailConfirmed bool      `json:"is_email_confirmed"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (u *User) Public() Public {
	return Public{
		ID:               u.ID,
		Username:         u.Username,
		Name:             u.Name,
		Email:            u.Email,
		Phone:            u.Phone,
		IsAdmin:          u.IsAdmin,
		IsEmailConfirmed: u.IsEmailConfirmed,
		CreatedAt:        u.CreatedAt,
		UpdatedAt:        u.UpdatedAt,
	}
}

// NormalizeEmail is applied to every stored and looked-up email.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

// WithTx returns a repository bound to the given transaction.
func (r *Repository) WithTx(tx *gorm.DB) *Repository { return &Repository{db: tx} }

func (r *Repository) Create(ctx context.Context, u *User) error {
	err := r.db.WithContext(ctx).Create(u).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ErrDuplicated
	}
	return err
}

func (r *Repository) FindByID(ctx context.Context, id string) (*User, error) {
	return r.first(ctx, "id = ?", id)
}

func (r *Repository) FindByUsername(ctx context.Context, username string) (*User, error) {
	return r.first(ctx, "username = ?", username)
}

// FindByEmail matches case-insensitively; legacy rows may contain mixed case.
func (r *Repository) FindByEmail(ctx context.Context, email string) (*User, error) {
	return r.first(ctx, "lower(email) = ?", NormalizeEmail(email))
}

// FindByLogin accepts either a username or an email address.
func (r *Repository) FindByLogin(ctx context.Context, login string) (*User, error) {
	login = strings.TrimSpace(login)
	if strings.Contains(login, "@") {
		return r.FindByEmail(ctx, login)
	}
	return r.FindByUsername(ctx, login)
}

func (r *Repository) UsernameExists(ctx context.Context, username string) (bool, error) {
	return r.exists(ctx, "username = ?", username)
}

func (r *Repository) EmailExists(ctx context.Context, email string) (bool, error) {
	return r.exists(ctx, "lower(email) = ?", NormalizeEmail(email))
}

func (r *Repository) MarkEmailConfirmed(ctx context.Context, id string) error {
	return r.db.WithContext(ctx).Model(&User{ID: id}).Update("is_email_confirmed", true).Error
}

func (r *Repository) UpdatePassword(ctx context.Context, id string, hash []byte) error {
	return r.db.WithContext(ctx).Model(&User{ID: id}).Update("password", hash).Error
}

func (r *Repository) first(ctx context.Context, query string, args ...any) (*User, error) {
	var u User
	err := r.db.WithContext(ctx).Where(query, args...).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *Repository) exists(ctx context.Context, query string, args ...any) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&User{}).Where(query, args...).Limit(1).Count(&n).Error
	return n > 0, err
}

// Author is the public byline attached to posts and comments.
type Author struct {
	ID       string  `json:"id"`
	Username string  `json:"username"`
	Name     *string `json:"name"`
}

func (u *User) Author() Author {
	return Author{ID: u.ID, Username: u.Username, Name: u.Name}
}
