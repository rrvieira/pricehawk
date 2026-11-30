// Package config loads how pricehawk is deployed from environment
// variables: where its database is and how much it logs. Everything else is
// set on its web page.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// Config is how pricehawk is deployed.
type Config struct {
	DatabasePath string
	LogLevel     slog.Level
}

// Load reads the configuration with getenv, typically os.Getenv. It reports
// every invalid variable at once.
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	c := Config{DatabasePath: "pricehawk.db", LogLevel: slog.LevelInfo}
	if v := strings.TrimSpace(getenv("DATABASE_PATH")); v != "" {
		c.DatabasePath = v
	}
	if v := strings.TrimSpace(getenv("LOG_LEVEL")); v != "" {
		if err := c.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, fmt.Errorf("LOG_LEVEL=%q: not one of debug, info, warn or error", v))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("invalid configuration:\n%w", err)
	}
	return c, nil
}
