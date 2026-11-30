package main

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/rrvieira/pricehawk/internal/checker"
	"github.com/rrvieira/pricehawk/internal/settings"
	"github.com/rrvieira/pricehawk/internal/store"
	"github.com/rrvieira/pricehawk/internal/telegram"
)

// live keeps the settings, and gives the checker what they configure
// whenever they change.
type live struct {
	store   *store.Store
	checker *checker.Checker
	http    *http.Client
	logger  *slog.Logger

	// mu serializes the changes of the settings.
	mu       sync.Mutex
	settings settings.Settings
}

// load puts the saved settings into effect. On the first start there are
// none: the defaults are saved.
func (l *live) load(ctx context.Context) error {
	saved, found, err := l.store.Settings(ctx)
	if err != nil {
		return err
	}
	if !found {
		saved = settings.Defaults()
		if err := l.store.SaveSettings(ctx, saved); err != nil {
			return err
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.settings = saved
	if err := l.apply(saved); err != nil {
		problems, _ := settings.AsProblems(err)
		l.logger.Warn("the settings are incomplete: finish them on the web page to start checking",
			"fields", strings.Join(slices.Sorted(maps.Keys(problems)), ","))
	}
	return nil
}

// apply gives the checker what s configures, unless s cannot be used. l.mu
// must be held.
func (l *live) apply(s settings.Settings) error {
	cfg, err := s.Config()
	if err != nil {
		return err
	}
	l.checker.Configure(checker.Config{
		Notifier: telegram.New(cfg.TelegramToken, cfg.ChatID, cfg.TopicID, cfg.PageURL, l.http),
		Interval: cfg.Interval,
	})
	return nil
}

// Settings returns the current settings.
func (l *live) Settings() settings.Settings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.settings
}

// UpdateSettings saves the settings changed to next, and puts them into
// effect.
func (l *live) UpdateSettings(ctx context.Context, next settings.Settings) (settings.Settings, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	updated, err := l.settings.Update(next)
	if err != nil {
		return settings.Settings{}, err
	}
	if err := l.store.SaveSettings(ctx, updated); err != nil {
		return settings.Settings{}, err
	}
	l.settings = updated
	if err := l.apply(updated); err != nil {
		// Update checked them already.
		return settings.Settings{}, err
	}
	l.logger.Info("settings changed")
	return updated, nil
}

// TestTelegram sends a test message as t says, with the saved bot token
// when t has none.
func (l *live) TestTelegram(ctx context.Context, t settings.Telegram) error {
	s := l.Settings()
	if strings.TrimSpace(t.Token) == "" {
		t.Token = s.Telegram.Token
	}
	s.Telegram = t
	cfg, err := s.Config()
	if err != nil {
		return err
	}
	return telegram.New(cfg.TelegramToken, cfg.ChatID, cfg.TopicID, cfg.PageURL, l.http).SendTest(ctx)
}

// TelegramChats returns the chats the bot with the given token, or the
// saved one when empty, got messages from lately.
func (l *live) TelegramChats(ctx context.Context, token string) ([]telegram.Chat, error) {
	if token == "" {
		token = l.Settings().Telegram.Token
	}
	if token == "" {
		return nil, settings.Problems{"telegram.token": "Required"}
	}
	return telegram.New(token, 0, 0, "", l.http).Chats(ctx)
}
