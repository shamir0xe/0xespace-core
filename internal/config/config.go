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
	Env  string `env:"APP_ENV" envDefault:"development"`
	HTTP HTTP
	DB   DB
	Log  Log
	Mail Mail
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
	if c.IsProduction() && c.Mail.Driver == "log" {
		return fmt.Errorf("MAIL_DRIVER=log is not allowed in production")
	}
	return nil
}
