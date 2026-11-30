// Package settings holds what pricehawk is set up with on its web page:
// where its Telegram alerts go, and how often products are checked. They are
// saved in the database, and can change while pricehawk runs.
package settings

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
)

// Settings are the settings as saved and edited. They are stored as JSON:
// their field names must not change.
type Settings struct {
	Telegram Telegram `json:"telegram"`
	// Interval is how often, in minutes, products are checked, unless set
	// otherwise for one.
	Interval int `json:"intervalMinutes"`
}

// Telegram tells where the alerts go.
type Telegram struct {
	// Token is the token of the bot that sends the alerts, and ChatID the
	// numeric ID of the chat they are sent to.
	Token  string `json:"token"`
	ChatID string `json:"chatId"`
	// TopicID is the numeric ID of the topic of the chat, if it is a group
	// with topics and the alerts go to one.
	TopicID string `json:"topicId"`
	// PageURL is the address of the web page the alerts link to, as reached
	// from where they are read. Without it, they link to the shops only.
	PageURL string `json:"pageUrl"`
}

// Defaults returns the settings pricehawk starts with. Those without a
// default are left empty.
func Defaults() Settings {
	return Settings{Interval: 60}
}

// Config is what valid settings configure.
type Config struct {
	TelegramToken string
	ChatID        int64
	// TopicID is 0 for none.
	TopicID  int64
	PageURL  string
	Interval time.Duration
}

// Config returns what s configures, or Problems telling what is missing or
// invalid in it.
func (s Settings) Config() (Config, error) {
	s = s.Normalized()
	c := checker{problems: Problems{}}
	cfg := Config{
		TelegramToken: c.required("telegram.token", s.Telegram.Token),
		ChatID:        c.chatID("telegram.chatId", s.Telegram.ChatID),
		TopicID:       c.topicID("telegram.topicId", s.Telegram.TopicID),
		PageURL:       c.url("telegram.pageUrl", s.Telegram.PageURL),
		Interval:      c.interval("intervalMinutes", s.Interval),
	}
	if len(c.problems) > 0 {
		return Config{}, c.problems
	}
	return cfg, nil
}

// Update returns next, as it replaces s. The bot token, left empty in next,
// is kept from s. It returns Problems when next cannot be used, in which case
// nothing must change.
func (s Settings) Update(next Settings) (Settings, error) {
	next = next.Normalized()
	if next.Telegram.Token == "" {
		next.Telegram.Token = s.Telegram.Token
	}
	if _, err := next.Config(); err != nil {
		return Settings{}, err
	}
	return next, nil
}

// Redacted returns a copy of s without its credentials, which never leave
// pricehawk, and tells which of them are set, by field.
func (s Settings) Redacted() (Settings, map[string]bool) {
	set := map[string]bool{"telegram.token": s.Telegram.Token != ""}
	s.Telegram.Token = ""
	return s, set
}

// Normalized returns s with surrounding spaces trimmed, and the page address
// without a trailing slash.
func (s Settings) Normalized() Settings {
	s.Telegram.Token = strings.TrimSpace(s.Telegram.Token)
	s.Telegram.ChatID = strings.TrimSpace(s.Telegram.ChatID)
	s.Telegram.TopicID = strings.TrimSpace(s.Telegram.TopicID)
	s.Telegram.PageURL = strings.TrimRight(strings.TrimSpace(s.Telegram.PageURL), "/")
	return s
}

// IntervalProblem tells what is wrong with checking a product every given
// number of minutes, for the web page, or returns "" when nothing is.
func IntervalProblem(minutes int) string {
	d := time.Duration(minutes) * time.Minute
	if d < product.MinInterval || d > product.MaxInterval {
		return fmt.Sprintf("Enter from %d minutes to %d days", int(product.MinInterval/time.Minute), int(product.MaxInterval/(24*time.Hour)))
	}
	return ""
}

// Problems tells what is missing or invalid in settings, by field. Fields are
// named by their JSON path, e.g. "telegram.chatId", and the messages are
// shown on the web page as they are.
type Problems map[string]string

func (p Problems) Error() string {
	var b strings.Builder
	b.WriteString("invalid settings")
	for i, field := range slices.Sorted(maps.Keys(p)) {
		sep := "; "
		if i == 0 {
			sep = ": "
		}
		fmt.Fprintf(&b, "%s%s: %s", sep, field, p[field])
	}
	return b.String()
}

// add records a problem of field, unless it has one already.
func (p Problems) add(field, msg string) {
	if _, ok := p[field]; !ok {
		p[field] = msg
	}
}

// AsProblems returns the Problems err holds, if any.
func AsProblems(err error) (Problems, bool) {
	return errors.AsType[Problems](err)
}

// checker checks values and collects what is wrong with them.
type checker struct {
	problems Problems
}

func (c *checker) required(field, v string) string {
	if v == "" {
		c.problems.add(field, "Required")
	}
	return v
}

func (c *checker) chatID(field, v string) int64 {
	if c.required(field, v) == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		c.problems.add(field, "Enter the numeric ID of the chat, like 123456789 or -1001234567890 for a group")
	}
	return n
}

func (c *checker) topicID(field, v string) int64 {
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		c.problems.add(field, "Enter the numeric ID of the topic, or leave it empty")
	}
	return n
}

// url checks an optional web address.
func (c *checker) url(field, v string) string {
	if v == "" {
		return ""
	}
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		c.problems.add(field, "Enter an address starting with http:// or https://")
	}
	return v
}

func (c *checker) interval(field string, minutes int) time.Duration {
	if msg := IntervalProblem(minutes); msg != "" {
		c.problems.add(field, msg)
	}
	return time.Duration(minutes) * time.Minute
}
