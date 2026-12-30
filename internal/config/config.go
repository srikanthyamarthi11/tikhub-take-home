// Package config loads runtime configuration from the environment.
//
// Every timing value is configurable because the verification script needs to
// exercise reservation expiry and settlement maturity without waiting 15
// minutes and 7 days respectively. Production defaults match the brief.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	DatabaseURL     string
	APIAddr         string
	MockPayURL      string
	ReservationTTL  time.Duration
	SettlementDelay time.Duration
	SecretEncKey    []byte
}

func Load() (Config, error) {
	c := Config{
		DatabaseURL: env("DATABASE_URL", "postgres://marketplace:marketplace@localhost:5433/marketplace?sslmode=disable"),
		APIAddr:     env("API_ADDR", ":8080"),
		MockPayURL:  env("MOCKPAY_URL", "http://localhost:8081"),
	}

	var err error
	if c.ReservationTTL, err = envDuration("RESERVATION_TTL", 15*time.Minute); err != nil {
		return c, err
	}
	if c.SettlementDelay, err = envDuration("SETTLEMENT_DELAY", 7*24*time.Hour); err != nil {
		return c, err
	}

	key := env("SECRET_ENC_KEY", "")
	if len(key) != 32 {
		return c, fmt.Errorf("config: SECRET_ENC_KEY must be exactly 32 bytes, got %d", len(key))
	}
	c.SecretEncKey = []byte(key)

	return c, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envDuration(k string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(k)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("config: %s=%q is not a duration: %w", k, v, err)
	}
	return d, nil
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
