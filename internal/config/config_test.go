package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Chdir(t.TempDir()) // empty folder: no .env file here
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MARKET_PROTECTION_PCT", "")
	t.Setenv("STARTING_BALANCE_PAISE", "")
	t.Setenv("RATE_LIMIT_PER_SEC", "")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.StartingBalancePaise != 100_000_000 || cfg.MarketProtectionPct != 5 {
		t.Errorf("defaults not applied: %+v", cfg)
	}
}

func TestLoadRejectsShortSecret(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("MARKET_PROTECTION_PCT", "")
	t.Setenv("RATE_LIMIT_PER_SEC", "")
	t.Setenv("JWT_SECRET", "too-short")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.RequireJWTSecret(); err == nil {
		t.Error("expected an error for a short JWT_SECRET")
	}
}

func TestDotEnvDoesNotOverrideRealEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := "# comment\nCFG_TEST_A=from-file\nCFG_TEST_B=from-file\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CFG_TEST_A", "from-env")
	t.Setenv("CFG_TEST_B", "") // registered with t so it is cleaned up after the test
	os.Unsetenv("CFG_TEST_B")

	if err := loadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("CFG_TEST_A"); got != "from-env" {
		t.Errorf("CFG_TEST_A = %q, want from-env", got)
	}
	if got := os.Getenv("CFG_TEST_B"); got != "from-file" {
		t.Errorf("CFG_TEST_B = %q, want from-file", got)
	}
}
