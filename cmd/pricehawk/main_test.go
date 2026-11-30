package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

var ui = fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Pricehawk</title>")}}

const (
	iphoneLink = "https://www.amazon.es/-/pt/dp/B0HJBHVVM2?crid=AH5FRSN1JYUA&th=1"
	unifiLink  = "https://eu.store.ui.com/eu/en/products/ua-intercom-viewer"
	mauserLink = "https://mauser.pt/095-3179/shelly-pro-dimmer-2pm"
	pageURL    = "http://pricehawk.test:7879"
)

var iphoneVariants = map[string][2]string{
	"B0HJBHVVM2": {"Preto", "1 TB"},
	"B0HJ9QM8HQ": {"Azul glacial", "256 GB"},
}

func TestMain(m *testing.M) {
	// The shops are fake: no need to spare them.
	shopGap = 0
	m.Run()
}

// TestEndToEnd runs pricehawk against fake shops and Telegram, from its first
// start: it sets Telegram up, watches products as the web page does, checks
// them, and restarts to check that nothing was lost. Run it with -v to see
// the messages and logs.
func TestEndToEnd(t *testing.T) {
	fake := newFakeServices(t)
	fake.setAmazon("B0HJBHVVM2", amazonPage{title: "Apple iPhone 18 Pro MAX 1 TB - preto", seller: "Amazon", price: "2337.00", variants: iphoneVariants})
	db := filepath.Join(t.TempDir(), "pricehawk.db")

	app := startApp(t, fake, db)
	if st := app.get(t, "/api/status"); st["configured"] != false {
		t.Errorf("status of a new pricehawk = %v, want not configured", st)
	}
	settings := app.get(t, "/api/settings")
	problems := settings["problems"].(map[string]any)
	if problems["telegram.token"] == nil || problems["telegram.chatId"] == nil {
		t.Errorf("problems of the first settings = %v, want the token and chat missing", problems)
	}
	// Nothing is checked until the alerts can be sent.
	app.request(t, http.MethodPost, "/api/products/1/check", nil, http.StatusConflict)

	t.Run("set up Telegram", func(t *testing.T) {
		chats := app.request(t, http.MethodPost, "/api/settings/telegram/chats", map[string]string{"token": telegramToken}, http.StatusOK)
		want := []any{map[string]any{"id": float64(telegramChat), "name": "Deals", "type": "supergroup",
			"topics": []any{map[string]any{"id": float64(telegramTopic), "name": "pricehawk"}}}}
		if !reflect.DeepEqual(chats["chats"], want) {
			t.Errorf("chats = %v, want %v", chats["chats"], want)
		}

		telegram := map[string]any{"token": telegramToken, "chatId": "-1001234567890", "topicId": "7", "pageUrl": pageURL}
		app.request(t, http.MethodPost, "/api/settings/telegram/test", telegram, http.StatusNoContent)
		app.request(t, http.MethodPut, "/api/settings", map[string]any{"telegram": telegram, "intervalMinutes": 30}, http.StatusOK)

		if st := app.get(t, "/api/status"); st["configured"] != true {
			t.Errorf("status = %v, want configured", st)
		}
		msgs := fake.sentMessages()
		if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "sends its alerts here") ||
			msgs[0].ChatID != telegramChat || msgs[0].ThreadID != telegramTopic {
			t.Errorf("messages = %+v, want the test message, in the topic", msgs)
		}
	})

	var iphoneID float64
	t.Run("watch an Amazon variant", func(t *testing.T) {
		preview := app.request(t, http.MethodPost, "/api/products/preview", map[string]string{"url": iphoneLink}, http.StatusOK)
		if preview["shop"] != "amazon.es" || preview["selected"] != 0.0 {
			t.Errorf("preview = %v, want amazon.es, with the variant of the link selected", preview)
		}
		items := preview["items"].([]any)
		first := items[0].(map[string]any)
		checkFields(t, first, map[string]any{
			"id":         "B0HJBHVVM2",
			"name":       "Apple iPhone 18 Pro MAX 1 TB - preto",
			"url":        "https://www.amazon.es/dp/B0HJBHVVM2",
			"attributes": []any{map[string]any{"name": "Cor", "value": "Preto"}, map[string]any{"name": "Tamanho", "value": "1 TB"}},
			"offers":     []any{map[string]any{"price": map[string]any{"cents": 233700.0, "currency": "EUR"}, "availability": "in_stock", "seller": ""}},
			"partial":    false,
		})
		if len(items) != 2 || items[1].(map[string]any)["partial"] != true {
			t.Errorf("items = %v, want the other variant, named only", items)
		}

		added := app.request(t, http.MethodPost, "/api/products", map[string]any{
			"url": iphoneLink, "itemId": "B0HJBHVVM2",
			"watch":           map[string]any{"stock": true, "price": true, "target": 220000, "otherSellers": false},
			"intervalMinutes": 0,
		}, http.StatusCreated)
		iphoneID = added["id"].(float64)
		app.request(t, http.MethodPost, "/api/products", map[string]any{
			"url": "https://www.amazon.es/dp/B0HJBHVVM2", "itemId": "B0HJBHVVM2", "watch": map[string]any{"stock": true},
		}, http.StatusConflict)
	})

	t.Run("price drop", func(t *testing.T) {
		fake.setAmazon("B0HJBHVVM2", amazonPage{title: "Apple iPhone 18 Pro MAX 1 TB - preto", seller: "Amazon", price: "2199.00", variants: iphoneVariants})
		checked := app.request(t, http.MethodPost, productPath(iphoneID, "/check"), nil, http.StatusOK)
		if price := checked["state"].(map[string]any)["price"]; !reflect.DeepEqual(price, map[string]any{"cents": 219900.0, "currency": "EUR"}) {
			t.Errorf("price after the check = %v, want €2,199.00", price)
		}
		want := `📉 <b>Price drop</b>
<a href="https://www.amazon.es/dp/B0HJBHVVM2">Apple iPhone 18 Pro MAX 1 TB - preto</a>
Preto · 1 TB
<b>€2,199.00</b> · was €2,337.00 · target €2,200.00

amazon.es · <a href="` + pageURL + `">pricehawk</a>`
		if msgs := fake.sentMessages(); msgs[len(msgs)-1].Text != want {
			t.Errorf("last message:\n%s\nwant\n%s", msgs[len(msgs)-1].Text, want)
		}
	})

	t.Run("choose a variant", func(t *testing.T) {
		preview := app.request(t, http.MethodPost, "/api/products/preview", map[string]string{"url": unifiLink}, http.StatusOK)
		if preview["selected"] != -1.0 || len(preview["items"].([]any)) != 2 {
			t.Errorf("preview = %v, want 2 variants, none selected", preview)
		}
		app.request(t, http.MethodPost, "/api/products", map[string]any{
			"url": unifiLink, "itemId": "UA-Intercom-Viewer-3", "watch": map[string]any{"stock": true}, "intervalMinutes": 15,
		}, http.StatusCreated)
		app.request(t, http.MethodPost, "/api/products", map[string]any{
			"url": unifiLink, "itemId": "UA-Intercom-Viewer-3", "watch": map[string]any{}, "intervalMinutes": 5,
		}, http.StatusUnprocessableEntity)
	})

	t.Run("blocked", func(t *testing.T) {
		added := app.request(t, http.MethodPost, "/api/products", map[string]any{
			"url": mauserLink, "itemId": "095-3179", "watch": map[string]any{"price": true},
		}, http.StatusCreated)
		fake.block("mauser.pt", true)
		var last map[string]any
		for range 3 {
			last = app.request(t, http.MethodPost, productPath(added["id"], "/check"), nil, http.StatusOK)
		}
		if st := last["state"].(map[string]any); st["failures"] != 3.0 || st["problem"] != "blocked" {
			t.Errorf("state after 3 failed checks = %v, want blocked 3 times", st)
		}
		msgs := fake.sentMessages()
		if text := msgs[len(msgs)-1].Text; !strings.Contains(text, "Can't check 1 product") || !strings.Contains(text, "mauser.pt: blocked") {
			t.Errorf("last message = %s, want the failure told", text)
		}

		fake.block("mauser.pt", false)
		app.request(t, http.MethodPost, productPath(added["id"], "/check"), nil, http.StatusOK)
		msgs = fake.sentMessages()
		if text := msgs[len(msgs)-1].Text; !strings.Contains(text, "Checking 1 product again") {
			t.Errorf("last message = %s, want the recovery told", text)
		}
	})

	t.Run("edit", func(t *testing.T) {
		updated := app.request(t, http.MethodPut, productPath(iphoneID, ""), map[string]any{
			"watch": map[string]any{"stock": true, "price": false, "target": 0, "otherSellers": true}, "intervalMinutes": 60, "paused": true,
		}, http.StatusOK)
		checkFields(t, updated, map[string]any{"intervalMinutes": 60.0, "paused": true})
	})

	list := app.products(t)
	if len(list) != 3 {
		t.Fatalf("listed %d products, want 3", len(list))
	}
	history := list[0]["history"].([]any)
	if len(history) != 2 {
		t.Errorf("iPhone history = %v, want 2 prices", history)
	}
	if err := app.stop(); err != nil {
		t.Fatalf("stopping: %v", err)
	}

	// Everything is kept across a restart.
	app = startApp(t, fake, db)
	if st := app.get(t, "/api/status"); st["configured"] != true {
		t.Errorf("status after restarting = %v, want configured", st)
	}
	if got := app.products(t); len(got) != 3 || got[0]["paused"] != true {
		t.Errorf("products after restarting = %v", got)
	}
	app.request(t, http.MethodDelete, productPath(iphoneID, ""), nil, http.StatusNoContent)
	if got := app.products(t); len(got) != 2 {
		t.Errorf("%d products left after deleting one, want 2", len(got))
	}
	if body := app.raw(t, "/"); !strings.Contains(body, "<title>Pricehawk</title>") {
		t.Errorf("GET / = %q, want the web UI", body)
	}
	if body := app.raw(t, "/settings"); !strings.Contains(body, "<title>Pricehawk</title>") {
		t.Errorf("GET /settings = %q, want the web UI", body)
	}
}

type app struct {
	url  string
	logs *syncBuffer
	stop func() error
}

func startApp(t *testing.T, fake *fakeServices, db string) *app {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := &app{url: "http://" + ln.Addr().String(), logs: &syncBuffer{}}
	env := map[string]string{"DATABASE_PATH": db, "LOG_LEVEL": "debug"}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, func(name string) string { return env[name] }, a.logs, ln, fake, ui)
	}()
	a.stop = sync.OnceValue(func() error {
		cancel()
		return <-done
	})
	t.Cleanup(func() {
		a.stop()
		if t.Failed() {
			t.Logf("logs:\n%s", a.logs.String())
		}
	})
	return a
}

func (a *app) get(t *testing.T, path string) map[string]any {
	t.Helper()
	return a.request(t, http.MethodGet, path, nil, http.StatusOK)
}

// raw returns the body of a GET of path.
func (a *app) raw(t *testing.T, path string) string {
	t.Helper()
	resp, err := http.Get(a.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func (a *app) products(t *testing.T) []map[string]any {
	t.Helper()
	var list []map[string]any
	for _, p := range a.get(t, "/api/products")["products"].([]any) {
		list = append(list, p.(map[string]any))
	}
	return list
}

// request sends body, unless nil, as JSON, checks the response status, and
// returns the decoded response, if any. Responses must not leak the bot
// token.
func (a *app) request(t *testing.T, method, path string, body any, wantStatus int) map[string]any {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, a.url+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s: status %d, want %d (body: %s)", method, path, resp.StatusCode, wantStatus, got)
	}
	if strings.Contains(string(got), "telegram-secret") {
		t.Errorf("%s %s leaks the bot token: %s", method, path, got)
	}
	if len(got) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(got, &out); err != nil {
		t.Fatalf("%s %s: decoding %s: %v", method, path, got, err)
	}
	return out
}

// productPath returns the API path of the product with the given ID, as
// decoded from JSON, followed by suffix.
func productPath(id any, suffix string) string {
	return fmt.Sprintf("/api/products/%d%s", int64(id.(float64)), suffix)
}

func checkFields(t *testing.T, got, want map[string]any) {
	t.Helper()
	for k, w := range want {
		if !reflect.DeepEqual(got[k], w) {
			t.Errorf("%s = %#v, want %#v", k, got[k], w)
		}
	}
}

// syncBuffer is a bytes.Buffer that pricehawk can log to while the test
// reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
