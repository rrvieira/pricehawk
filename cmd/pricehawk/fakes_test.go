package main

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	telegramToken = "123:telegram-secret"
	telegramChat  = -1001234567890
	telegramTopic = 7
)

// fakeServices impersonates the shops and Telegram, and fails any request
// to another host.
type fakeServices struct {
	t   *testing.T
	mux *http.ServeMux

	mu       sync.Mutex
	messages []telegramMessage
	// amazon holds the pages of amazon.es, by ASIN.
	amazon map[string]amazonPage
	// blocked holds the hosts that answer with a challenge.
	blocked map[string]bool
	reads   []string
}

type telegramMessage struct {
	ChatID   int64  `json:"chat_id"`
	ThreadID int64  `json:"message_thread_id"`
	Text     string `json:"text"`
}

// amazonPage is what a product page of amazon.es shows.
type amazonPage struct {
	title string
	// seller is who sells it in the buy box, if anyone does, at price.
	seller string
	price  string
	// variants are the values of the colour and size of each variant, by
	// ASIN.
	variants map[string][2]string
}

func newFakeServices(t *testing.T) *fakeServices {
	f := &fakeServices{t: t, amazon: map[string]amazonPage{}, blocked: map[string]bool{}}
	f.mux = http.NewServeMux()
	f.mux.HandleFunc("GET www.amazon.es/dp/{asin}", f.amazonProduct)
	f.mux.HandleFunc("GET www.amazon.es/gp/product/ajax/aodAjaxMain/", func(w http.ResponseWriter, r *http.Request) {
		// Nobody else sells anything.
		w.Write([]byte(`<div id="aod-container"></div>`))
	})
	f.mux.HandleFunc("GET eu.store.ui.com/eu/en/products/ua-intercom-viewer", f.unifi)
	f.mux.HandleFunc("GET mauser.pt/095-3179/shelly-pro-dimmer-2pm", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><head><script type="application/ld+json">{"@context":"https://schema.org/","@type":"Product",
"name":"Shelly Pro Dimmer 2PM","sku":"095-3179","offers":{"@type":"Offer","price":"51.83","priceCurrency":"EUR","availability":"https://schema.org/InStock"}}</script></head></html>`))
	})
	f.mux.HandleFunc("POST api.telegram.org/{bot}/{method}", f.telegram)
	return f
}

func (f *fakeServices) RoundTrip(req *http.Request) (*http.Response, error) {
	switch req.URL.Host {
	case "www.amazon.es", "eu.store.ui.com", "mauser.pt", "api.telegram.org":
	default:
		return nil, fmt.Errorf("unexpected request to %s", req.URL.Host)
	}
	f.mu.Lock()
	f.reads = append(f.reads, req.URL.String())
	blocked := f.blocked[req.URL.Host]
	f.mu.Unlock()

	rec := httptest.NewRecorder()
	if blocked {
		rec.Header().Set("Cf-Mitigated", "challenge")
		rec.WriteHeader(http.StatusForbidden)
		rec.WriteString("<title>Just a moment...</title>")
	} else {
		f.mux.ServeHTTP(rec, req)
	}
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

func (f *fakeServices) setAmazon(asin string, p amazonPage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.amazon[asin] = p
}

func (f *fakeServices) block(host string, blocked bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blocked[host] = blocked
}

func (f *fakeServices) sentMessages() []telegramMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.messages)
}

func (f *fakeServices) amazonProduct(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	p, ok := f.amazon[r.PathValue("asin")]
	f.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<html><body><span id="productTitle"> %s </span>`, html.EscapeString(p.title))
	fmt.Fprintf(&b, `<img id="landingImage" src="https://m.media-amazon.com/images/I/%s.jpg">`, r.PathValue("asin"))
	if p.seller != "" {
		fmt.Fprintf(&b, `<div class="twister-plus-buying-options-price-data">{"desktop_buybox_group_1":[{"priceAmount":%s,"buyingOptionType":"NEW"}]}</div>`, p.price)
		fmt.Fprintf(&b, `<div offer-display-feature-name="desktop-merchant-info"><span class="offer-display-feature-text-message">%s</span></div>`, p.seller)
		b.WriteString(`<input id="add-to-cart-button" type="submit">`)
	}
	fmt.Fprintf(&b, `<input type="hidden" name="ASIN" value="%s">`, r.PathValue("asin"))
	if len(p.variants) > 0 {
		values, _ := json.Marshal(p.variants)
		fmt.Fprintf(&b, `<script>var d = {"currentAsin" : "%s", "dimensions" : ["color_name","size_name"], "dimensionValuesDisplayData" : %s, "variationDisplayLabels" : {"color_name":"Cor","size_name":"Tamanho"}};</script>`,
			r.PathValue("asin"), values)
	}
	b.WriteString(`</body></html>`)
	w.Write([]byte(b.String()))
}

func (f *fakeServices) unifi(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte(`<html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"ProductGroup","name":"Access Intercom Viewer","hasVariant":[
{"@type":"Product","name":"Access Intercom Viewer / Single Unit","sku":"UA-Intercom-Viewer","url":"https://eu.store.ui.com/eu/en/products/ua-intercom-viewer?variant=ua-intercom-viewer","offers":{"@type":"Offer","availability":"https://schema.org/OutOfStock","priceSpecification":{"price":139,"priceCurrency":"EUR"}}},
{"@type":"Product","name":"Access Intercom Viewer / 3-Pack","sku":"UA-Intercom-Viewer-3","url":"https://eu.store.ui.com/eu/en/products/ua-intercom-viewer?variant=ua-intercom-viewer-3","offers":{"@type":"Offer","availability":"https://schema.org/OutOfStock","priceSpecification":{"price":405,"priceCurrency":"EUR"}}}
]}</script></head><body></body></html>`))
}

func (f *fakeServices) telegram(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("bot") != "bot"+telegramToken {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"ok": false, "error_code": 401, "description": "Unauthorized"}`))
		return
	}
	body, _ := io.ReadAll(r.Body)
	switch r.PathValue("method") {
	case "sendMessage":
		var m telegramMessage
		if err := json.Unmarshal(body, &m); err != nil {
			f.t.Errorf("decoding a Telegram message: %v", err)
		}
		f.mu.Lock()
		f.messages = append(f.messages, m)
		f.mu.Unlock()
		w.Write([]byte(`{"ok": true, "result": {}}`))
	case "getUpdates":
		fmt.Fprintf(w, `{"ok": true, "result": [{"update_id": 1, "message": {"chat": {"id": %d, "title": "Deals", "type": "supergroup"},
			"message_thread_id": %d, "is_topic_message": true, "text": "/start", "reply_to_message": {"forum_topic_created": {"name": "pricehawk"}}}}]}`,
			telegramChat, telegramTopic)
	default:
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"ok": false, "description": "Not Found"}`))
	}
}
