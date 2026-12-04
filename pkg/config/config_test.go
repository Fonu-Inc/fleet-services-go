package config

import (
	"strings"
	"testing"
	"time"
)

func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		env     string
		secret  string
		wantErr bool
	}{
		{"prod default secret fails", "production", defaultJWTSecret, true},
		{"prod empty secret fails", "prod", "", true},
		{"prod real secret ok", "production", "s3cr3t", false},
		{"dev default secret ok", "development", defaultJWTSecret, false},
		{"dev empty secret ok", "development", "", false},
		{"unknown env treated as non-prod", "staging", defaultJWTSecret, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Environment: tc.env, JWTSecret: tc.secret}
			err := cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
		})
	}
}

func TestIsProduction(t *testing.T) {
	for _, env := range []string{"production", "prod"} {
		if !(Config{Environment: env}).IsProduction() {
			t.Errorf("%q should be production", env)
		}
	}
	for _, env := range []string{"development", "staging", ""} {
		if (Config{Environment: env}).IsProduction() {
			t.Errorf("%q should not be production", env)
		}
	}
}

func TestLoadMigrateOnStart(t *testing.T) {
	t.Setenv("DB_MIGRATE_ON_START", "")
	if !Load("DISPATCH", "3005").MigrateOnStart {
		t.Fatal("migrations must run at startup when DB_MIGRATE_ON_START is unset")
	}

	t.Setenv("DB_MIGRATE_ON_START", "false")
	if Load("DISPATCH", "3005").MigrateOnStart {
		t.Fatal("DB_MIGRATE_ON_START=false must disable migrations")
	}
}

func TestLoadMigrateLockTimeout(t *testing.T) {
	t.Setenv("DB_MIGRATE_LOCK_TIMEOUT", "")
	cfg := Load("DISPATCH", "3005")
	if cfg.MigrateLockTimeout != DefaultMigrateLockTimeout {
		t.Fatalf("default lock timeout = %v, want %v", cfg.MigrateLockTimeout, DefaultMigrateLockTimeout)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default lock timeout must validate: %v", err)
	}

	t.Setenv("DB_MIGRATE_LOCK_TIMEOUT", "90s")
	if cfg := Load("DISPATCH", "3005"); cfg.MigrateLockTimeout != 90*time.Second {
		t.Fatalf("lock timeout = %v, want 90s", cfg.MigrateLockTimeout)
	}

	for _, value := range []string{"0s", "-1m", "five minutes", "0"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("DB_MIGRATE_LOCK_TIMEOUT", value)
			cfg := Load("DISPATCH", "3005")
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("DB_MIGRATE_LOCK_TIMEOUT=%q was accepted", value)
			}
			if !strings.Contains(err.Error(), "DB_MIGRATE_LOCK_TIMEOUT") {
				t.Fatalf("error does not name the setting: %v", err)
			}
		})
	}
}

func TestLoadNormalizesEnvironment(t *testing.T) {
	t.Setenv("APP_ENV", "  PRODUCTION ")
	cfg := Load("DISPATCH", "3005")
	if cfg.Environment != "production" {
		t.Fatalf("expected normalized environment 'production', got %q", cfg.Environment)
	}
	if !cfg.IsProduction() {
		t.Fatalf("expected IsProduction true")
	}
}
