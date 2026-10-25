// Package auth implements registration, email verification, login sessions and
// password reset on top of the existing users/tokens/verifications tables.
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/config"
	"github.com/shamir0xe/0xespace-core/internal/mail"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

var (
	ErrInvalidCredentials   = errors.New("invalid login or password")
	ErrEmailNotVerified     = errors.New("email address is not verified")
	ErrAlreadyVerified      = errors.New("email address is already verified")
	ErrUsernameTaken        = errors.New("username is already taken")
	ErrEmailTaken           = errors.New("email address is already registered")
	ErrCodeInvalid          = errors.New("code is invalid")
	ErrCodeExpired          = errors.New("code has expired")
	ErrCodeAttemptsExceeded = errors.New("too many wrong attempts for this code")
	ErrUnauthenticated      = errors.New("invalid or expired token")
)

// Session is the result of a successful login.
type Session struct {
	Token string
	User  *user.User
}

type Service struct {
	db        *gorm.DB
	users     *user.Repository
	tokens    *tokenStore
	codes     *codeStore
	mailer    mail.Mailer
	cfg       config.Auth
	log       *slog.Logger
	now       func() time.Time
	dummyHash []byte
}

func NewService(db *gorm.DB, mailer mail.Mailer, cfg config.Auth, log *slog.Logger) (*Service, error) {
	// Compared against when the user doesn't exist, so login timing doesn't reveal it.
	dummy, err := bcrypt.GenerateFromPassword([]byte("timing-equalizer"), cfg.BcryptCost)
	if err != nil {
		return nil, fmt.Errorf("generate dummy hash: %w", err)
	}
	return &Service{
		db:     db,
		users:  user.NewRepository(db),
		tokens: &tokenStore{db: db},
		codes: &codeStore{
			db:          db,
			ttl:         cfg.CodeTTL,
			maxAttempts: cfg.CodeMaxAttempts,
			cooldown:    cfg.CodeResendCooldown,
			maxPerHour:  cfg.CodeMaxPerHour,
		},
		mailer:    mailer,
		cfg:       cfg,
		log:       log,
		now:       func() time.Time { return time.Now().UTC() },
		dummyHash: dummy,
	}, nil
}

type RegisterInput struct {
	Username string
	Email    string
	Password string
	Name     string
}

// Register creates an unverified user and emails a verification code. The
// returned bool reports whether the email was sent; if not, the client can resend.
func (s *Service) Register(ctx context.Context, in RegisterInput) (*user.User, bool, error) {
	in.Username = strings.TrimSpace(in.Username)
	in.Email = user.NormalizeEmail(in.Email)
	if err := validateUsername(in.Username); err != nil {
		return nil, false, err
	}
	if err := validateEmail(in.Email); err != nil {
		return nil, false, err
	}
	if err := validatePassword(in.Password); err != nil {
		return nil, false, err
	}

	if taken, err := s.users.UsernameExists(ctx, in.Username); err != nil {
		return nil, false, err
	} else if taken {
		return nil, false, ErrUsernameTaken
	}
	if taken, err := s.users.EmailExists(ctx, in.Email); err != nil {
		return nil, false, err
	} else if taken {
		return nil, false, ErrEmailTaken
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), s.cfg.BcryptCost)
	if err != nil {
		return nil, false, err
	}
	u := &user.User{Username: in.Username, Email: in.Email, Password: hash}
	if name := strings.TrimSpace(in.Name); name != "" {
		u.Name = &name
	}

	var code string
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.users.WithTx(tx).Create(ctx, u); err != nil {
			if errors.Is(err, user.ErrDuplicated) {
				return ErrUsernameTaken // lost a race with a concurrent registration
			}
			return err
		}
		code, err = s.codes.withTx(tx).issue(ctx, u.ID, PurposeEmailVerification, s.now())
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return u, s.sendCode(ctx, u, PurposeEmailVerification, code), nil
}

// VerifyEmail confirms the user's email with a code and logs them in.
func (s *Service) VerifyEmail(ctx context.Context, login, code string) (*Session, error) {
	u, err := s.users.FindByLogin(ctx, login)
	if errors.Is(err, user.ErrNotFound) {
		return nil, ErrCodeInvalid
	}
	if err != nil {
		return nil, err
	}
	if u.IsEmailConfirmed {
		return nil, ErrAlreadyVerified
	}

	var token string
	err = s.consumeCode(ctx, u.ID, PurposeEmailVerification, code, func(tx *gorm.DB) error {
		if err := s.users.WithTx(tx).MarkEmailConfirmed(ctx, u.ID); err != nil {
			return err
		}
		token, err = s.tokens.withTx(tx).create(ctx, u.ID, s.now())
		return err
	})
	if err != nil {
		return nil, err
	}
	u.IsEmailConfirmed = true
	return &Session{Token: token, User: u}, nil
}

// ResendVerification emails a new code. It never reveals whether the email is
// registered: unknown, already verified and rate-limited requests all succeed silently.
func (s *Service) ResendVerification(ctx context.Context, email string) error {
	u, err := s.users.FindByEmail(ctx, email)
	if errors.Is(err, user.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if u.IsEmailConfirmed {
		return nil
	}
	return s.issueAndSend(ctx, u, PurposeEmailVerification)
}

func (s *Service) Login(ctx context.Context, login, password string) (*Session, error) {
	u, err := s.users.FindByLogin(ctx, login)
	if errors.Is(err, user.ErrNotFound) {
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(password))
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword(u.Password, []byte(password)) != nil {
		return nil, ErrInvalidCredentials
	}
	if !u.IsEmailConfirmed {
		return nil, ErrEmailNotVerified
	}
	token, err := s.tokens.create(ctx, u.ID, s.now())
	if err != nil {
		return nil, err
	}
	return &Session{Token: token, User: u}, nil
}

// Logout revokes a single token (one device).
func (s *Service) Logout(ctx context.Context, tokenID string) error {
	return s.tokens.delete(ctx, tokenID)
}

// ForgotPassword emails a password reset code; like ResendVerification it never
// reveals whether the email is registered.
func (s *Service) ForgotPassword(ctx context.Context, email string) error {
	u, err := s.users.FindByEmail(ctx, email)
	if errors.Is(err, user.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.issueAndSend(ctx, u, PurposePasswordReset)
}

// ResetPassword sets a new password using a reset code and logs out every device.
// Proving ownership of the mailbox also confirms the email address.
func (s *Service) ResetPassword(ctx context.Context, email, code, newPassword string) error {
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	u, err := s.users.FindByEmail(ctx, email)
	if errors.Is(err, user.ErrNotFound) {
		return ErrCodeInvalid
	}
	if err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.cfg.BcryptCost)
	if err != nil {
		return err
	}
	return s.consumeCode(ctx, u.ID, PurposePasswordReset, code, func(tx *gorm.DB) error {
		users := s.users.WithTx(tx)
		if err := users.UpdatePassword(ctx, u.ID, hash); err != nil {
			return err
		}
		if err := users.MarkEmailConfirmed(ctx, u.ID); err != nil {
			return err
		}
		return s.tokens.withTx(tx).deleteForUser(ctx, u.ID)
	})
}

// Authenticate resolves a bearer token to its user, enforcing the idle and
// absolute lifetimes, and refreshes the token's last-used time.
func (s *Service) Authenticate(ctx context.Context, bearer string) (*user.User, *Token, error) {
	t, err := s.tokens.find(ctx, bearer)
	if errors.Is(err, errTokenNotFound) {
		return nil, nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, nil, err
	}

	now := s.now()
	if now.Sub(t.UpdatedAt) > s.cfg.TokenIdleTTL || now.Sub(t.CreatedAt) > s.cfg.TokenMaxTTL {
		if err := s.tokens.delete(ctx, t.ID); err != nil {
			return nil, nil, err
		}
		return nil, nil, ErrUnauthenticated
	}
	if now.Sub(t.UpdatedAt) > s.cfg.TokenTouchInterval {
		if err := s.tokens.touch(ctx, t.ID, now); err != nil {
			return nil, nil, err
		}
		t.UpdatedAt = now
	}

	u, err := s.users.FindByID(ctx, t.UserID)
	if errors.Is(err, user.ErrNotFound) {
		return nil, nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, nil, err
	}
	return u, t, nil
}

// consumeCode verifies a code and runs onSuccess in the same transaction. A wrong
// code still commits the incremented attempt counter before reporting ErrCodeInvalid.
func (s *Service) consumeCode(ctx context.Context, userID string, purpose Purpose, code string, onSuccess func(tx *gorm.DB) error) error {
	mismatch := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		err := s.codes.withTx(tx).consume(ctx, userID, purpose, strings.TrimSpace(code), s.now())
		if errors.Is(err, errCodeMismatch) {
			mismatch = true
			return nil
		}
		if err != nil {
			return err
		}
		return onSuccess(tx)
	})
	if err != nil {
		return err
	}
	if mismatch {
		return ErrCodeInvalid
	}
	return nil
}

func (s *Service) issueAndSend(ctx context.Context, u *user.User, purpose Purpose) error {
	code, err := s.codes.issue(ctx, u.ID, purpose, s.now())
	if errors.Is(err, errCodeRateLimited) {
		s.log.InfoContext(ctx, "code not sent: rate limited", slog.String("user_id", u.ID), slog.String("purpose", string(purpose)))
		return nil
	}
	if err != nil {
		return err
	}
	s.sendCode(ctx, u, purpose, code)
	return nil
}

// sendCode emails a code and reports whether it was sent. Failures are logged,
// never returned: the code is already stored and the user can ask for a new one.
func (s *Service) sendCode(ctx context.Context, u *user.User, purpose Purpose, code string) bool {
	build := mail.VerificationEmail
	if purpose == PurposePasswordReset {
		build = mail.PasswordResetEmail
	}
	msg, err := build(u.Email, mail.CodeData{Username: u.Username, Code: code, UserID: u.ID})
	if err == nil {
		err = s.mailer.Send(ctx, msg)
	}
	if err != nil {
		s.log.ErrorContext(ctx, "send code email", slog.String("user_id", u.ID),
			slog.String("purpose", string(purpose)), slog.Any("error", err))
		return false
	}
	return true
}
