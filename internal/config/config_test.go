package config

import (
	"strings"
	"testing"
)

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("DB_USER", "u")
	t.Setenv("DB_PASSWORD", "p@ss/word")
	t.Setenv("DB_NAME", "space")
}

func TestLoadDefaults(t *testing.T) {
	setRequired(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTP.Addr != ":8080" || cfg.Mail.Driver != "log" || cfg.IsProduction() {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	dsn := cfg.DB.DSN()
	if !strings.Contains(dsn, "p%40ss%2Fword") || !strings.Contains(dsn, "timezone=UTC") {
		t.Fatalf("unexpected dsn: %s", dsn)
	}
}

func TestLoadRejectsLogMailerInProduction(t *testing.T) {
	setRequired(t)
	t.Setenv("APP_ENV", "production")
	if _, err := Load(); err == nil {
		t.Fatal("expected an error for MAIL_DRIVER=log in production")
	}
}

func TestLoadRequiresDB(t *testing.T) {
	t.Setenv("DB_USER", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected an error when DB settings are missing")
	}
}
