// Package config loads settings from environment variables.
// For local runs it also reads a .env file (real env vars win over .env).
package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	HTTPAddr             string
	DatabaseURL          string
	JWTSecret            string
	StartingBalancePaise int64
	MarketProtectionPct  int64
	NATSURL              string
	RedisAddr            string
	RateLimitPerSec      int64
}

// Load reads the config. It fails if a required value is missing or bad.
func Load() (Config, error) {
	if err := loadDotEnv(".env"); err != nil {
		return Config{}, err
	}

	cfg := Config{
		HTTPAddr:    getEnv("HTTP_ADDR", ":8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		JWTSecret:   os.Getenv("JWT_SECRET"),
		NATSURL:     getEnv("NATS_URL", "nats://localhost:4222"),
		RedisAddr:   getEnv("REDIS_ADDR", "localhost:6379"),
	}
	var err error
	if cfg.StartingBalancePaise, err = getInt("STARTING_BALANCE_PAISE", 100_000_000); err != nil { // ₹10,00,000
		return Config{}, err
	}
	if cfg.MarketProtectionPct, err = getInt("MARKET_PROTECTION_PCT", 5); err != nil {
		return Config{}, err
	}
	if cfg.RateLimitPerSec, err = getInt("RATE_LIMIT_PER_SEC", 10); err != nil {
		return Config{}, err
	}

	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if cfg.MarketProtectionPct <= 0 || cfg.MarketProtectionPct >= 100 {
		return Config{}, errors.New("MARKET_PROTECTION_PCT must be between 1 and 99")
	}
	if cfg.RateLimitPerSec <= 0 {
		return Config{}, errors.New("RATE_LIMIT_PER_SEC must be > 0")
	}
	return cfg, nil
}

// RequireJWTSecret checks the JWT secret. Only the exchange needs it
// (the ledger never handles logins), so it is not part of Load.
func (c Config) RequireJWTSecret() error {
	if len(c.JWTSecret) < 32 {
		return errors.New("JWT_SECRET must be at least 32 characters")
	}
	return nil
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getInt(key string, def int64) (int64, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return n, nil
}

// loadDotEnv reads KEY=VALUE lines from path into the environment.
// Lines starting with # are comments. A missing file is not an error.
// A variable that is already set is NOT overwritten.
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if _, exists := os.LookupEnv(key); !exists {
			os.Setenv(key, strings.TrimSpace(value))
		}
	}
	return sc.Err()
}
