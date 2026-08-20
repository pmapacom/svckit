package svckit

import (
	"fmt"
	"os"
)

// Config is the common configuration of a stateless domain service. Every
// replica reads the same env, so the service stays stateless and scalable.
type Config struct {
	HTTPAddr    string
	DatabaseURL string
}

// ConfigFromEnv loads Config from the environment. envPrefix names the
// service-specific listen-address variable (e.g. "USER" → USER_HTTP_ADDR);
// DATABASE_URL is shared by convention and required.
func ConfigFromEnv(envPrefix string) (Config, error) {
	c := Config{
		HTTPAddr:    Getenv(envPrefix+"_HTTP_ADDR", ":8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
	}
	if c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL is required")
	}
	return c, nil
}

// Getenv returns the env var k, or def when unset/empty.
func Getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
