package settings

import (
	"reflect"
	"testing"
	"time"
)

func valid() Settings {
	return Settings{
		Telegram: Telegram{Token: "123:secret", ChatID: "-1001234567890", TopicID: "7", PageURL: "http://nas:7879"},
		Interval: 60,
	}
}

func TestConfig(t *testing.T) {
	cfg, err := valid().Config()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{TelegramToken: "123:secret", ChatID: -1001234567890, TopicID: 7, PageURL: "http://nas:7879", Interval: time.Hour}
	if cfg != want {
		t.Errorf("Config = %+v, want %+v", cfg, want)
	}

	s := valid()
	s.Telegram.TopicID, s.Telegram.PageURL = "", ""
	if _, err := s.Config(); err != nil {
		t.Errorf("Config without the optional settings = %v", err)
	}
}

func TestConfigProblems(t *testing.T) {
	s := Settings{Telegram: Telegram{ChatID: "@mychannel", TopicID: "general", PageURL: "nas:7879"}, Interval: 5}
	_, err := s.Config()
	problems, ok := AsProblems(err)
	if !ok {
		t.Fatalf("Config = %v, want Problems", err)
	}
	for _, f := range []string{"telegram.token", "telegram.chatId", "telegram.topicId", "telegram.pageUrl", "intervalMinutes"} {
		if problems[f] == "" {
			t.Errorf("no problem with %s; problems: %v", f, problems)
		}
	}
	if len(problems) != 5 {
		t.Errorf("problems = %v, want 5", problems)
	}
	if Defaults().Interval != 60 {
		t.Errorf("default interval = %d minutes, want 60", Defaults().Interval)
	}
	for minutes, ok := range map[int]bool{14: false, 15: true, 1440: true, 10080: true, 10081: false} {
		if got := IntervalProblem(minutes) == ""; got != ok {
			t.Errorf("IntervalProblem(%d) = %q", minutes, IntervalProblem(minutes))
		}
	}
}

func TestUpdateKeepsToken(t *testing.T) {
	next := valid()
	next.Telegram.Token = ""
	next.Telegram.ChatID = " 42 "
	next.Telegram.PageURL = "http://nas:7879/"
	got, err := valid().Update(next)
	if err != nil {
		t.Fatal(err)
	}
	want := valid()
	want.Telegram.ChatID = "42"
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Update = %+v, want %+v", got, want)
	}

	next.Interval = 1
	if _, err := valid().Update(next); err == nil {
		t.Error("Update accepted an interval of 1 minute")
	}
}

func TestRedacted(t *testing.T) {
	r, secrets := valid().Redacted()
	if r.Telegram.Token != "" || !secrets["telegram.token"] {
		t.Errorf("Redacted = %+v, %v; want no token, and that it is set", r, secrets)
	}
	if _, secrets := (Settings{}).Redacted(); secrets["telegram.token"] {
		t.Error("an empty token is reported as set")
	}
}
