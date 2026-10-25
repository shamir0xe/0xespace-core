package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"gorm.io/gorm"
)

var errTokenNotFound = errors.New("token not found")

// Token maps the existing "tokens" table. ID holds the SHA-256 (hex) of the
// bearer token; the token itself is only ever known to the client.
// UpdatedAt is the last time the token was used.
type Token struct {
	ID        string `gorm:"primaryKey"`
	UserID    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (Token) TableName() string { return "tokens" }

func newBearerToken() (plain, id string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	plain = base64.RawURLEncoding.EncodeToString(b)
	return plain, hashToken(plain)
}

func hashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

type tokenStore struct {
	db *gorm.DB
}

func (s *tokenStore) withTx(tx *gorm.DB) *tokenStore { return &tokenStore{db: tx} }

func (s *tokenStore) create(ctx context.Context, userID string, now time.Time) (string, error) {
	plain, id := newBearerToken()
	t := Token{ID: id, UserID: userID, CreatedAt: now, UpdatedAt: now}
	if err := s.db.WithContext(ctx).Create(&t).Error; err != nil {
		return "", err
	}
	return plain, nil
}

func (s *tokenStore) find(ctx context.Context, plain string) (*Token, error) {
	var t Token
	err := s.db.WithContext(ctx).Where("id = ?", hashToken(plain)).First(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errTokenNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *tokenStore) touch(ctx context.Context, id string, at time.Time) error {
	return s.db.WithContext(ctx).Model(&Token{}).Where("id = ?", id).UpdateColumn("updated_at", at).Error
}

func (s *tokenStore) delete(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Delete(&Token{}, "id = ?", id).Error
}

func (s *tokenStore) deleteForUser(ctx context.Context, userID string) error {
	return s.db.WithContext(ctx).Delete(&Token{}, "user_id = ?", userID).Error
}
