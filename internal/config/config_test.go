package config

import (
	"log/slog"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(name string) string { return vars[name] }
	}

	c, err := Load(env(nil))
	if err != nil || c != (Config{DatabasePath: "pricehawk.db", LogLevel: slog.LevelInfo}) {
		t.Errorf("Load of nothing = %+v, %v; want the defaults", c, err)
	}

	c, err = Load(env(map[string]string{"DATABASE_PATH": " /data/pricehawk.db ", "LOG_LEVEL": "debug"}))
	if err != nil || c != (Config{DatabasePath: "/data/pricehawk.db", LogLevel: slog.LevelDebug}) {
		t.Errorf("Load = %+v, %v", c, err)
	}

	if _, err := Load(env(map[string]string{"LOG_LEVEL": "loud"})); err == nil || !strings.Contains(err.Error(), "LOG_LEVEL") {
		t.Errorf("Load with an invalid level = %v, want an error naming LOG_LEVEL", err)
	}
}
