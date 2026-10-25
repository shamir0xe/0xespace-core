package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Purpose string

const (
	PurposeEmailVerification Purpose = "email_verification"
	PurposePasswordReset     Purpose = "password_reset"
)

// Verification maps the "verifications" table. Every issued code is a row, so
// the rows of the last hour drive the resend limits; only the latest one is valid.
type Verification struct {
	ID        string `gorm:"primaryKey"`
	UserID    string
	Code      string
	By        string `gorm:"column:by"` // legacy enum verifiedby: 'EMAIL' | 'PHONE'
	TryCount  int
	Purpose   Purpose
	ExpiresAt *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (Verification) TableName() string { return "verifications" }

var (
	errCodeRateLimited = errors.New("code requested too often")
	errCodeMismatch    = errors.New("code does not match")
)

type codeStore struct {
	db          *gorm.DB
	ttl         time.Duration
	maxAttempts int
	cooldown    time.Duration
	maxPerHour  int
}

func (s *codeStore) withTx(tx *gorm.DB) *codeStore {
	c := *s
	c.db = tx
	return &c
}

// issue creates a new code unless the user is within the cooldown or over the hourly cap.
func (s *codeStore) issue(ctx context.Context, userID string, purpose Purpose, now time.Time) (string, error) {
	db := s.db.WithContext(ctx)

	var recent []Verification
	err := db.Where("user_id = ? AND purpose = ? AND created_at > ?", userID, purpose, now.Add(-time.Hour)).
		Order("created_at DESC").Find(&recent).Error
	if err != nil {
		return "", err
	}
	if len(recent) >= s.maxPerHour || (len(recent) > 0 && now.Sub(recent[0].CreatedAt) < s.cooldown) {
		return "", errCodeRateLimited
	}

	if err := db.Delete(&Verification{}, "user_id = ? AND purpose = ? AND created_at < ?",
		userID, purpose, now.Add(-24*time.Hour)).Error; err != nil {
		return "", err
	}

	code, err := newCode()
	if err != nil {
		return "", err
	}
	expires := now.Add(s.ttl)
	v := Verification{
		ID:        ulid.Make().String(),
		UserID:    userID,
		Code:      code,
		By:        "EMAIL",
		Purpose:   purpose,
		ExpiresAt: &expires,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := db.Create(&v).Error; err != nil {
		return "", err
	}
	return code, nil
}

// consume checks code against the latest code of the user. It must run inside a
// transaction. On errCodeMismatch the incremented attempt counter must be committed.
func (s *codeStore) consume(ctx context.Context, userID string, purpose Purpose, code string, now time.Time) error {
	db := s.db.WithContext(ctx)

	var v Verification
	err := db.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND purpose = ?", userID, purpose).
		Order("created_at DESC").First(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrCodeInvalid
	}
	if err != nil {
		return err
	}

	switch {
	case v.ExpiresAt == nil || !now.Before(*v.ExpiresAt):
		return ErrCodeExpired
	case v.TryCount >= s.maxAttempts:
		return ErrCodeAttemptsExceeded
	case subtle.ConstantTimeCompare([]byte(v.Code), []byte(code)) != 1:
		if err := db.Model(&v).UpdateColumn("try_count", gorm.Expr("try_count + 1")).Error; err != nil {
			return err
		}
		return errCodeMismatch
	}
	return db.Delete(&Verification{}, "user_id = ? AND purpose = ?", userID, purpose).Error
}

func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}
