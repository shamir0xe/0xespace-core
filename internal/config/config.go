// Package config loads application settings from environment variables.
package config

import (
	"fmt"
	"net/url"
	"time"

	"github.com/caarlos0/env/v11"
)

const (
	EnvDevelopment = "development"
	EnvProduction  = "production"
)

type Config struct {
	Env   string `env:"APP_ENV" envDefault:"development"`
	HTTP  HTTP
	DB    DB
	Log   Log
	Mail  Mail
	Auth  Auth
	Blog  Blog
	Lobby Lobby
	AI    AI
	Cards Cards
}

type HTTP struct {
	Addr               string        `env:"HTTP_ADDR" envDefault:":8080"`
	ReadHeaderTimeout  time.Duration `env:"HTTP_READ_HEADER_TIMEOUT" envDefault:"5s"`
	ReadTimeout        time.Duration `env:"HTTP_READ_TIMEOUT" envDefault:"15s"`
	WriteTimeout       time.Duration `env:"HTTP_WRITE_TIMEOUT" envDefault:"15s"`
	IdleTimeout        time.Duration `env:"HTTP_IDLE_TIMEOUT" envDefault:"60s"`
	ShutdownTimeout    time.Duration `env:"HTTP_SHUTDOWN_TIMEOUT" envDefault:"10s"`
	CORSAllowedOrigins []string      `env:"CORS_ALLOWED_ORIGINS" envSeparator:","`
	TrustedProxies     []string      `env:"HTTP_TRUSTED_PROXIES" envSeparator:","`
}

type DB struct {
	Host            string        `env:"DB_HOST" envDefault:"localhost"`
	Port            int           `env:"DB_PORT" envDefault:"5432"`
	User            string        `env:"DB_USER,required,notEmpty"`
	Password        string        `env:"DB_PASSWORD,required,notEmpty"`
	Name            string        `env:"DB_NAME,required,notEmpty"`
	SSLMode         string        `env:"DB_SSLMODE" envDefault:"disable"`
	MaxOpenConns    int           `env:"DB_MAX_OPEN_CONNS" envDefault:"10"`
	MaxIdleConns    int           `env:"DB_MAX_IDLE_CONNS" envDefault:"5"`
	ConnMaxLifetime time.Duration `env:"DB_CONN_MAX_LIFETIME" envDefault:"30m"`
}

// DSN returns a pgx connection string. The session time zone is pinned to UTC
// because the existing schema stores `timestamp without time zone` values in UTC.
func (d DB) DSN() string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(d.User, d.Password),
		Host:   fmt.Sprintf("%s:%d", d.Host, d.Port),
		Path:   d.Name,
	}
	q := url.Values{}
	q.Set("sslmode", d.SSLMode)
	q.Set("timezone", "UTC")
	u.RawQuery = q.Encode()
	return u.String()
}

type Log struct {
	Level  string `env:"LOG_LEVEL" envDefault:"info"`
	Format string `env:"LOG_FORMAT" envDefault:"json"`
}

type Mail struct {
	// Driver is either "smtp" or "log" (prints messages instead of sending them).
	Driver   string `env:"MAIL_DRIVER" envDefault:"log"`
	From     string `env:"MAIL_FROM" envDefault:"0xespace <no-reply@0xespace.com>"`
	SMTPHost string `env:"SMTP_HOST" envDefault:"localhost"`
	SMTPPort int    `env:"SMTP_PORT" envDefault:"25"`
	SMTPUser string `env:"SMTP_USERNAME"`
	SMTPPass string `env:"SMTP_PASSWORD"`
	// SMTPTLS is one of "none", "starttls" or "tls".
	SMTPTLS     string        `env:"SMTP_TLS" envDefault:"starttls"`
	SMTPTimeout time.Duration `env:"SMTP_TIMEOUT" envDefault:"10s"`
}

type Auth struct {
	// A token expires after TokenIdleTTL without use, and TokenMaxTTL after login regardless.
	TokenIdleTTL time.Duration `env:"AUTH_TOKEN_IDLE_TTL" envDefault:"3h"`
	TokenMaxTTL  time.Duration `env:"AUTH_TOKEN_MAX_TTL" envDefault:"720h"`
	// TokenTouchInterval limits how often a token's last-used time is written.
	TokenTouchInterval time.Duration `env:"AUTH_TOKEN_TOUCH_INTERVAL" envDefault:"1m"`

	CodeTTL            time.Duration `env:"AUTH_CODE_TTL" envDefault:"15m"`
	CodeMaxAttempts    int           `env:"AUTH_CODE_MAX_ATTEMPTS" envDefault:"5"`
	CodeResendCooldown time.Duration `env:"AUTH_CODE_RESEND_COOLDOWN" envDefault:"60s"`
	CodeMaxPerHour     int           `env:"AUTH_CODE_MAX_PER_HOUR" envDefault:"5"`

	// RateLimitPerMinute applies per client IP to every /auth endpoint.
	RateLimitPerMinute int `env:"AUTH_RATE_LIMIT_PER_MINUTE" envDefault:"20"`
	BcryptCost         int `env:"AUTH_BCRYPT_COST" envDefault:"12"`
}

type Blog struct {
	// CommentRateLimitPerMinute applies per user to creating comments.
	CommentRateLimitPerMinute int `env:"COMMENT_RATE_LIMIT_PER_MINUTE" envDefault:"5"`
}

type Lobby struct {
	// MessageRateLimitPerMinute applies per user to posting lobby messages.
	MessageRateLimitPerMinute int `env:"LOBBY_MESSAGE_RATE_LIMIT_PER_MINUTE" envDefault:"30"`
}

// AI configures the "ai" command's provider. Without OPENROUTER_API_KEY the
// chat endpoint answers 503.
type AI struct {
	// Provider is the backend that answers; only "openrouter" for now.
	Provider          string `env:"AI_PROVIDER" envDefault:"openrouter"`
	OpenRouterAPIKey  string `env:"OPENROUTER_API_KEY"`
	OpenRouterBaseURL string `env:"OPENROUTER_BASE_URL" envDefault:"https://openrouter.ai/api/v1"`
	// Model is an OpenRouter model id; see .env.example for cheaper ones.
	Model     string        `env:"AI_MODEL" envDefault:"openai/gpt-4.1-mini"`
	Timeout   time.Duration `env:"AI_TIMEOUT" envDefault:"45s"`
	MaxTokens int           `env:"AI_MAX_TOKENS" envDefault:"800"`
	// HistoryMessages is how many earlier messages of the session are sent along.
	HistoryMessages int `env:"AI_HISTORY_MESSAGES" envDefault:"20"`
	// MaxCostPerUserUSD caps a non-admin user's spending over all sessions; 0 = no cap.
	MaxCostPerUserUSD  float64 `env:"AI_MAX_COST_PER_USER_USD" envDefault:"0.5"`
	RateLimitPerMinute int     `env:"AI_RATE_LIMIT_PER_MINUTE" envDefault:"10"`
}

type Cards struct {
	// NewPerDay is how many new flash cards a user studies a day, as in Anki.
	NewPerDay int `env:"FLASHCARD_NEW_PER_DAY" envDefault:"20"`
}

func Load() (Config, error) {
	cfg, err := env.ParseAs[Config]()
	if err != nil {
		return Config{}, fmt.Errorf("parse env: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) IsProduction() bool { return c.Env == EnvProduction }

func (c Config) validate() error {
	switch c.Env {
	case EnvDevelopment, EnvProduction:
	default:
		return fmt.Errorf("APP_ENV must be %q or %q, got %q", EnvDevelopment, EnvProduction, c.Env)
	}
	switch c.Mail.Driver {
	case "smtp", "log":
	default:
		return fmt.Errorf("MAIL_DRIVER must be \"smtp\" or \"log\", got %q", c.Mail.Driver)
	}
	switch c.Mail.SMTPTLS {
	case "none", "starttls", "tls":
	default:
		return fmt.Errorf("SMTP_TLS must be \"none\", \"starttls\" or \"tls\", got %q", c.Mail.SMTPTLS)
	}
	if c.Auth.BcryptCost < 10 || c.Auth.BcryptCost > 15 {
		return fmt.Errorf("AUTH_BCRYPT_COST must be between 10 and 15, got %d", c.Auth.BcryptCost)
	}
	if c.Auth.CodeMaxAttempts < 1 || c.Auth.CodeMaxPerHour < 1 || c.Auth.RateLimitPerMinute < 1 || c.Blog.CommentRateLimitPerMinute < 1 {
		return fmt.Errorf("AUTH_CODE_MAX_ATTEMPTS, AUTH_CODE_MAX_PER_HOUR, AUTH_RATE_LIMIT_PER_MINUTE and COMMENT_RATE_LIMIT_PER_MINUTE must be positive")
	}
	if c.AI.Provider != "openrouter" {
		return fmt.Errorf("AI_PROVIDER must be \"openrouter\", got %q", c.AI.Provider)
	}
	if c.AI.Timeout <= 0 || c.AI.MaxTokens < 1 || c.AI.RateLimitPerMinute < 1 {
		return fmt.Errorf("AI_TIMEOUT, AI_MAX_TOKENS and AI_RATE_LIMIT_PER_MINUTE must be positive")
	}
	if c.Cards.NewPerDay < 0 {
		return fmt.Errorf("FLASHCARD_NEW_PER_DAY can't be negative")
	}
	if c.AI.HistoryMessages < 0 || c.AI.MaxCostPerUserUSD < 0 {
		return fmt.Errorf("AI_HISTORY_MESSAGES and AI_MAX_COST_PER_USER_USD can't be negative")
	}
	if c.IsProduction() && c.Mail.Driver == "log" {
		return fmt.Errorf("MAIL_DRIVER=log is not allowed in production")
	}
	return nil
}
