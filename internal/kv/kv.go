// Package kv is the site's key/value store (the "generals" table): profile
// links, about-me text and similar content edited by the admin.
package kv

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/shamir0xe/0xe-space-api/internal/httpx"
	"github.com/shamir0xe/0xe-space-api/internal/user"
)

var (
	ErrNotFound = errors.New("key not found")
	keyRe       = regexp.MustCompile(`^[a-z0-9_.-]{1,64}$`)
)

// Entry maps the existing "generals" table. UserID is the last editor.
type Entry struct {
	ID        string `gorm:"primaryKey"`
	Key       string
	Value     string
	UserID    string
	IsPublic  bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (Entry) TableName() string { return "generals" }

type Public struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	Public    bool      `json:"public"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (e *Entry) Public() Public {
	return Public{Key: e.Key, Value: e.Value, Public: e.IsPublic, UpdatedAt: e.UpdatedAt}
}

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) Get(ctx context.Context, key string) (*Entry, error) {
	var e Entry
	err := r.db.WithContext(ctx).First(&e, "key = ?", key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (r *Repository) List(ctx context.Context) ([]Entry, error) {
	var out []Entry
	err := r.db.WithContext(ctx).Order("key").Find(&out).Error
	return out, err
}

// Set creates or updates a key in one statement. A nil public keeps the
// current visibility (new keys are private).
func (r *Repository) Set(ctx context.Context, key, value, userID string, public *bool) (*Entry, error) {
	now := time.Now().UTC()
	e := Entry{ID: ulid.Make().String(), Key: key, Value: value, UserID: userID, CreatedAt: now, UpdatedAt: now}
	update := []string{"value", "user_id", "updated_at"}
	if public != nil {
		e.IsPublic = *public
		update = append(update, "is_public")
	}
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns(update),
	}).Create(&e).Error
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, key)
}

type Handler struct {
	repo *Repository
}

func NewHandler(db *gorm.DB) *Handler { return &Handler{repo: NewRepository(db)} }

// Middlewares used by Register.
type Middlewares struct {
	Auth         gin.HandlerFunc
	OptionalAuth gin.HandlerFunc
	Admin        gin.HandlerFunc // runs after Auth
}

func (h *Handler) Register(rg *gin.RouterGroup, mw Middlewares) {
	rg.GET("/kv", mw.Auth, mw.Admin, h.list)
	rg.GET("/kv/:key", mw.OptionalAuth, h.get)
	rg.PUT("/kv/:key", mw.Auth, mw.Admin, h.set)
}

// get serves public keys to everyone and private keys to admins only; private
// keys look exactly like missing ones to everybody else.
func (h *Handler) get(c *gin.Context) {
	e, err := h.repo.Get(c.Request.Context(), c.Param("key"))
	if errors.Is(err, ErrNotFound) || (err == nil && !e.IsPublic && !isAdmin(c)) {
		httpx.Abort(c, httpx.NewError(http.StatusNotFound, httpx.ErrNotFound.Code, ErrNotFound.Error()))
		return
	}
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, e.Public())
}

func (h *Handler) list(c *gin.Context) {
	entries, err := h.repo.List(c.Request.Context())
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out := make([]Public, len(entries))
	for i := range entries {
		out[i] = entries[i].Public()
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

func (h *Handler) set(c *gin.Context) {
	key := c.Param("key")
	if !keyRe.MatchString(key) {
		httpx.Abort(c, httpx.NewError(http.StatusBadRequest, "validation_failed", "key must match ^[a-z0-9_.-]{1,64}$"))
		return
	}
	var req struct {
		Value  *string `json:"value" binding:"required"`
		Public *bool   `json:"public"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	e, err := h.repo.Set(c.Request.Context(), key, *req.Value, user.Current(c).ID, req.Public)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, e.Public())
}

func isAdmin(c *gin.Context) bool {
	u := user.Current(c)
	return u != nil && u.IsAdmin
}
