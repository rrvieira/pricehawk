package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/shop"
)

const token = "123:secret-token"

// fakeTelegram records the messages sent to it. Its fail function, when set,
// decides the response to each message; updates answers getUpdates.
type fakeTelegram struct {
	t        *testing.T
	messages []map[string]any
	fail     func(n int) (status int, body string)
	updates  string
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+token+"/")
	if !ok {
		f.t.Errorf("path = %q, want the bot token in it", r.URL.Path)
	}
	body, _ := io.ReadAll(r.Body)
	switch method {
	case "getUpdates":
		w.Write([]byte(`{"ok": true, "result": ` + f.updates + `}`))
	case "sendMessage":
		var msg map[string]any
		if err := json.Unmarshal(body, &msg); err != nil {
			f.t.Errorf("decoding message: %v", err)
		}
		n := len(f.messages)
		f.messages = append(f.messages, msg)
		if f.fail != nil {
			if status, body := f.fail(n); status != 0 {
				w.WriteHeader(status)
				w.Write([]byte(body))
				return
			}
		}
		w.Write([]byte(`{"ok": true, "result": {}}`))
	default:
		f.t.Errorf("unexpected method %s", method)
	}
}

func newTestClient(t *testing.T, topicID int64) (*Client, *fakeTelegram) {
	t.Helper()
	f := &fakeTelegram{t: t}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	c := New(token, -100123, topicID, "http://nas:7879", srv.Client())
	c.baseURL = srv.URL
	c.sleep = func(context.Context, time.Duration) error { return nil }
	return c, f
}

func eur(cents int64) shop.Money {
	return shop.Money{Cents: cents, Currency: "EUR"}
}

func iphone() product.Product {
	return product.Product{
		URL:        "https://www.amazon.es/dp/B0HJBHVVM2",
		Name:       "Apple iPhone 18 Pro MAX 1 TB - preto",
		Attributes: []shop.Attribute{{Name: "Cor", Value: "Preto"}, {Name: "Tamanho", Value: "1 TB"}},
		Watch:      product.Watch{Stock: true, Price: true, Target: 220000},
		State:      product.State{Price: eur(219900), Availability: shop.InStock},
	}
}

func TestNotifyDeal(t *testing.T) {
	c, f := newTestClient(t, 7)

	zelda := product.Product{
		URL:   "https://www.amazon.es/dp/B0HJ8K5MDK",
		Name:  "La leyenda de Zelda: Ocarina del tiempo <Switch 2>",
		Watch: product.Watch{Stock: true, OtherSellers: true},
		State: product.State{Price: eur(7235), Availability: shop.InStock, Seller: "Amazon UK"},
	}
	for _, d := range []struct {
		p product.Product
		a product.Alert
	}{
		{iphone(), product.Alert{PriceDrop: true, Was: eur(233700)}},
		{zelda, product.Alert{BackInStock: true}},
	} {
		if err := c.NotifyDeal(t.Context(), d.p, d.a); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		`📉 <b>Price drop</b>
<a href="https://www.amazon.es/dp/B0HJBHVVM2">Apple iPhone 18 Pro MAX 1 TB - preto</a>
Preto · 1 TB
<b>€2,199.00</b> · was €2,337.00 · target €2,200.00

amazon.es · <a href="http://nas:7879">pricehawk</a>`,
		`🟢 <b>Back in stock</b>
<a href="https://www.amazon.es/dp/B0HJ8K5MDK">La leyenda de Zelda: Ocarina del tiempo &lt;Switch 2&gt;</a>
<b>€72.35</b> · sold by Amazon UK

amazon.es · <a href="http://nas:7879">pricehawk</a>`,
	}
	if len(f.messages) != len(want) {
		t.Fatalf("sent %d messages, want %d", len(f.messages), len(want))
	}
	for i, m := range f.messages {
		if m["text"] != want[i] {
			t.Errorf("message %d:\n%s\nwant\n%s", i, m["text"], want[i])
		}
		if m["chat_id"] != -100123.0 || m["message_thread_id"] != 7.0 || m["parse_mode"] != "HTML" {
			t.Errorf("message %d sent with %v, want chat -100123, topic 7, HTML", i, m)
		}
	}
}

func TestNotifyFailuresAndRecovered(t *testing.T) {
	c, f := newTestClient(t, 0)
	since := time.Date(2026, 11, 30, 10, 15, 0, 0, time.Local)

	blocked := iphone()
	blocked.State = product.State{Problem: product.Blocked, FailingSince: since}
	down := product.Product{
		URL: "https://mauser.pt/095-3179/x", Name: "Shelly Pro Dimmer 2PM",
		State: product.State{Problem: product.Unreachable, Error: "unexpected status 503", FailingSince: since},
	}
	if err := c.NotifyFailures(t.Context(), []product.Product{blocked, down}); err != nil {
		t.Fatal(err)
	}
	recovered := iphone()
	if err := c.NotifyRecovered(t.Context(), []product.Product{recovered}); err != nil {
		t.Fatal(err)
	}
	if err := c.NotifyFailures(t.Context(), nil); err != nil {
		t.Fatal(err)
	}

	want := []string{
		`⚠️ <b>Can't check 2 products</b>
• <a href="https://www.amazon.es/dp/B0HJBHVVM2">Apple iPhone 18 Pro MAX 1 TB - preto (Preto · 1 TB)</a> · amazon.es: blocked by the shop, which took pricehawk for a bot, since 30 Nov 10:15
• <a href="https://mauser.pt/095-3179/x">Shelly Pro Dimmer 2PM</a> · mauser.pt: the shop can&#39;t be reached (unexpected status 503), since 30 Nov 10:15

They're still checked, and you're told once they can be again.
<a href="http://nas:7879">Open pricehawk</a>`,
		`✅ <b>Checking 1 product again</b>
• <a href="https://www.amazon.es/dp/B0HJBHVVM2">Apple iPhone 18 Pro MAX 1 TB - preto (Preto · 1 TB)</a> · amazon.es · €2,199.00 · in stock

<a href="http://nas:7879">Open pricehawk</a>`,
	}
	if len(f.messages) != len(want) {
		t.Fatalf("sent %d messages, want %d (none for no failures)", len(f.messages), len(want))
	}
	for i, m := range f.messages {
		if m["text"] != want[i] {
			t.Errorf("message %d:\n%s\nwant\n%s", i, m["text"], want[i])
		}
		if _, ok := m["message_thread_id"]; ok {
			t.Errorf("message %d sent to a topic, without one set", i)
		}
	}
}

func TestSendRetries(t *testing.T) {
	c, f := newTestClient(t, 0)
	f.fail = func(n int) (int, string) {
		if n == 0 {
			return http.StatusTooManyRequests, `{"ok": false, "error_code": 429, "description": "Too Many Requests: retry after 3", "parameters": {"retry_after": 3}}`
		}
		return 0, ""
	}
	if err := c.SendTest(t.Context()); err != nil {
		t.Fatalf("SendTest = %v, want success on the second attempt", err)
	}
	if len(f.messages) != 2 {
		t.Errorf("sent %d times, want 2", len(f.messages))
	}

	f.messages = nil
	f.fail = func(int) (int, string) {
		return http.StatusBadRequest, `{"ok": false, "error_code": 400, "description": "Bad Request: chat not found"}`
	}
	err := c.SendTest(t.Context())
	if err == nil || err.Error() != "telegram: sendMessage: Bad Request: chat not found" {
		t.Errorf("SendTest = %v, want Telegram's description", err)
	}
	if strings.Contains(err.Error(), token) {
		t.Error("the error leaks the token")
	}
	if len(f.messages) != 1 {
		t.Errorf("sent %d times, want 1: it isn't worth trying again", len(f.messages))
	}
}

func TestChats(t *testing.T) {
	c, f := newTestClient(t, 0)
	f.updates = `[
	{"update_id": 1, "my_chat_member": {"chat": {"id": -1001, "title": "Deals", "type": "supergroup"}}},
	{"update_id": 2, "message": {"chat": {"id": -1001, "title": "Deals", "type": "supergroup"}, "message_thread_id": 7, "is_topic_message": true,
		"text": "/start", "reply_to_message": {"forum_topic_created": {"name": "pricehawk"}}}},
	{"update_id": 3, "message": {"chat": {"id": -1001, "title": "Deals", "type": "supergroup"}, "message_thread_id": 9, "is_topic_message": true, "text": "/start@bot"}},
	{"update_id": 4, "message": {"chat": {"id": 42, "first_name": "Ana", "type": "private"}, "text": "hi"}},
	{"update_id": 5, "message": {"chat": {"id": -1001, "title": "Deals", "type": "supergroup"}, "message_thread_id": 7, "is_topic_message": true, "text": "again"}}
]`
	chats, err := c.Chats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []Chat{
		{ID: -1001, Name: "Deals", Type: "supergroup", Topics: []Topic{{ID: 7, Name: "pricehawk"}, {ID: 9}}},
		{ID: 42, Name: "Ana", Type: "private", Topics: []Topic{}},
	}
	if !reflect.DeepEqual(chats, want) {
		t.Errorf("Chats = %+v, want %+v", chats, want)
	}
}
