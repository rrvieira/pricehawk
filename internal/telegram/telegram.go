// Package telegram sends pricehawk's alerts to a Telegram chat, or to a
// topic of one, through a bot.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/shop"
)

const (
	apiURL = "https://api.telegram.org"

	// maxAttempts bounds how many times a message is sent when Telegram
	// asks to retry later.
	maxAttempts = 3
	// maxListed bounds how many products a message lists, and maxName how
	// long their names get, to stay below Telegram's limit of 4096
	// characters.
	maxListed = 15
	maxName   = 80
	// maxResponse bounds how much of a response is read.
	maxResponse = 4 << 20
)

// Client sends messages to a Telegram chat through a bot.
type Client struct {
	token   string
	chatID  int64
	topicID int64
	pageURL string
	http    *http.Client
	baseURL string
	sleep   func(context.Context, time.Duration) error
}

// New returns a Client that sends messages as the bot with the given token
// to the chat with the given ID, in the topic with the given ID unless 0.
// Messages link to pageURL, pricehawk's page, unless empty.
func New(token string, chatID, topicID int64, pageURL string, hc *http.Client) *Client {
	return &Client{
		token:   token,
		chatID:  chatID,
		topicID: topicID,
		pageURL: pageURL,
		http:    hc,
		baseURL: apiURL,
		sleep:   sleep,
	}
}

// NotifyDeal tells what a check of p found: that it is back in stock, that
// its price dropped, or both.
func (c *Client) NotifyDeal(ctx context.Context, p product.Product, a product.Alert) error {
	var b strings.Builder
	switch {
	case a.BackInStock && a.PriceDrop:
		b.WriteString("🟢 <b>Back in stock, at a lower price</b>")
	case a.BackInStock:
		b.WriteString("🟢 <b>Back in stock</b>")
	default:
		b.WriteString("📉 <b>Price drop</b>")
	}
	fmt.Fprintf(&b, "\n%s", link(p.URL, p.Name))
	if attrs := attributes(p.Attributes); attrs != "" {
		fmt.Fprintf(&b, "\n%s", esc(attrs))
	}

	st := p.State
	var line []string
	if st.Price.Known() {
		line = append(line, "<b>"+esc(st.Price.String())+"</b>")
	}
	if a.Was.Known() {
		line = append(line, "was "+esc(a.Was.String()))
	}
	if p.Watch.Price && p.Watch.Target > 0 && st.Price.Known() {
		line = append(line, "target "+esc(shop.Money{Cents: p.Watch.Target, Currency: st.Price.Currency}.String()))
	}
	if st.Availability == shop.PreOrder {
		line = append(line, "pre-order")
	}
	if st.Seller != "" {
		line = append(line, "sold by "+esc(st.Seller))
	}
	if len(line) > 0 {
		fmt.Fprintf(&b, "\n%s", strings.Join(line, " · "))
	}
	b.WriteString("\n\n" + c.footer(p.Shop()))
	return c.send(ctx, b.String())
}

// NotifyFailures tells that the products ps can't be checked, and why.
func (c *Client) NotifyFailures(ctx context.Context, ps []product.Product) error {
	if len(ps) == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️ <b>Can't check %s</b>", count(len(ps), "product"))
	c.list(&b, ps, func(p product.Product) string {
		reason := problems[p.State.Problem]
		if p.State.Problem == product.Unreachable && p.State.Error != "" {
			reason += " (" + p.State.Error + ")"
		}
		return fmt.Sprintf("%s: %s, since %s", p.Shop(), reason, p.State.FailingSince.Local().Format("2 Jan 15:04"))
	})
	b.WriteString("\n\nThey're still checked, and you're told once they can be again.")
	if c.pageURL != "" {
		b.WriteString("\n" + link(c.pageURL, "Open pricehawk"))
	}
	return c.send(ctx, b.String())
}

// NotifyRecovered tells that the products ps can be checked again, after
// failures that were told.
func (c *Client) NotifyRecovered(ctx context.Context, ps []product.Product) error {
	if len(ps) == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "✅ <b>Checking %s again</b>", count(len(ps), "product"))
	c.list(&b, ps, func(p product.Product) string {
		st := p.State
		parts := []string{p.Shop()}
		if st.Price.Known() {
			parts = append(parts, st.Price.String())
		}
		parts = append(parts, availabilities[st.Availability])
		return strings.Join(parts, " · ")
	})
	if c.pageURL != "" {
		b.WriteString("\n\n" + link(c.pageURL, "Open pricehawk"))
	}
	return c.send(ctx, b.String())
}

// SendTest sends a message telling that the alerts arrive.
func (c *Client) SendTest(ctx context.Context) error {
	msg := "✅ <b>pricehawk</b> sends its alerts here."
	if c.pageURL != "" {
		msg += "\n" + link(c.pageURL, "Open pricehawk")
	}
	return c.send(ctx, msg)
}

// problems tell, for people, why a product can't be checked.
var problems = map[product.Problem]string{
	product.Blocked:     "blocked by the shop, which took pricehawk for a bot",
	product.Unreadable:  "no price or stock found, the shop may have changed its page",
	product.VariantGone: "the variant watched is no longer on the page",
	product.PageGone:    "the page no longer exists",
	product.Unreachable: "the shop can't be reached",
}

var availabilities = map[shop.Availability]string{
	shop.InStock:    "in stock",
	shop.PreOrder:   "pre-order",
	shop.OutOfStock: "out of stock",
}

// list writes a line per product, at most maxListed, with what detail
// tells of it.
func (c *Client) list(b *strings.Builder, ps []product.Product, detail func(product.Product) string) {
	for _, p := range ps[:min(len(ps), maxListed)] {
		name := p.Name
		if attrs := attributes(p.Attributes); attrs != "" {
			name += " (" + attrs + ")"
		}
		fmt.Fprintf(b, "\n• %s · %s", link(p.URL, shorten(name, maxName)), esc(detail(p)))
	}
	if more := len(ps) - maxListed; more > 0 {
		fmt.Fprintf(b, "\n<i>…and %d more</i>", more)
	}
}

func (c *Client) footer(shopName string) string {
	if c.pageURL == "" {
		return esc(shopName)
	}
	return esc(shopName) + " · " + link(c.pageURL, "pricehawk")
}

// Chat is a chat the bot is in, with the topics of it seen.
type Chat struct {
	ID int64 `json:"id"`
	// Name is the title of a group or channel, or the name of a person.
	Name string `json:"name"`
	// Type is private, group, supergroup or channel.
	Type   string  `json:"type"`
	Topics []Topic `json:"topics"`
}

// Topic is a topic of a group.
type Topic struct {
	ID int64 `json:"id"`
	// Name is empty when the messages seen don't tell it.
	Name string `json:"name"`
}

// Chats returns the chats the bot got messages from lately, and their
// topics, from Telegram's pending updates. A message to the bot, or a
// command such as /start in a topic, brings its chat and topic up.
func (c *Client) Chats(ctx context.Context) ([]Chat, error) {
	type message struct {
		Chat struct {
			ID        int64  `json:"id"`
			Title     string `json:"title"`
			FirstName string `json:"first_name"`
			LastName  string `json:"last_name"`
			Username  string `json:"username"`
			Type      string `json:"type"`
		} `json:"chat"`
		ThreadID       int64 `json:"message_thread_id"`
		IsTopicMessage bool  `json:"is_topic_message"`
		TopicCreated   *struct {
			Name string `json:"name"`
		} `json:"forum_topic_created"`
		ReplyTo *struct {
			TopicCreated *struct {
				Name string `json:"name"`
			} `json:"forum_topic_created"`
		} `json:"reply_to_message"`
	}
	var updates []struct {
		Message           *message `json:"message"`
		EditedMessage     *message `json:"edited_message"`
		ChannelPost       *message `json:"channel_post"`
		EditedChannelPost *message `json:"edited_channel_post"`
		MyChatMember      *message `json:"my_chat_member"`
	}
	if err := c.call(ctx, "getUpdates", map[string]any{"timeout": 0}, &updates); err != nil {
		return nil, err
	}

	var chats []Chat
	index := map[int64]int{}
	for _, u := range updates {
		for _, m := range []*message{u.Message, u.EditedMessage, u.ChannelPost, u.EditedChannelPost, u.MyChatMember} {
			if m == nil || m.Chat.ID == 0 {
				continue
			}
			i, ok := index[m.Chat.ID]
			if !ok {
				name := m.Chat.Title
				if name == "" {
					name = strings.TrimSpace(m.Chat.FirstName + " " + m.Chat.LastName)
				}
				if name == "" {
					name = m.Chat.Username
				}
				i = len(chats)
				index[m.Chat.ID] = i
				chats = append(chats, Chat{ID: m.Chat.ID, Name: name, Type: m.Chat.Type, Topics: []Topic{}})
			}
			if !m.IsTopicMessage || m.ThreadID == 0 {
				continue
			}
			var name string
			switch {
			case m.TopicCreated != nil:
				name = m.TopicCreated.Name
			case m.ReplyTo != nil && m.ReplyTo.TopicCreated != nil:
				name = m.ReplyTo.TopicCreated.Name
			}
			topics := chats[i].Topics
			if j := slices.IndexFunc(topics, func(t Topic) bool { return t.ID == m.ThreadID }); j >= 0 {
				if topics[j].Name == "" {
					topics[j].Name = name
				}
			} else {
				chats[i].Topics = append(topics, Topic{ID: m.ThreadID, Name: name})
			}
		}
	}
	return chats, nil
}

// send sends an HTML message, waiting and trying again when Telegram reports
// that too many messages were sent.
func (c *Client) send(ctx context.Context, text string) error {
	msg := map[string]any{
		"chat_id":    c.chatID,
		"text":       text,
		"parse_mode": "HTML",
		// The links are to shops, whose previews would only get in the way.
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	if c.topicID != 0 {
		msg["message_thread_id"] = c.topicID
	}
	for attempt := 1; ; attempt++ {
		err := c.call(ctx, "sendMessage", msg, nil)
		ae, ok := errors.AsType[*apiError](err)
		if err == nil || !ok || ae.retryAfter == 0 || attempt == maxAttempts {
			return err
		}
		if err := c.sleep(ctx, ae.retryAfter); err != nil {
			return err
		}
	}
}

// apiError is an error Telegram reported.
type apiError struct {
	method      string
	description string
	retryAfter  time.Duration
}

func (e *apiError) Error() string {
	return fmt.Sprintf("telegram: %s: %s", e.method, e.description)
}

// call calls a method of the Bot API with params, and decodes its result
// into out unless nil.
//
// Errors never include the request URL, which holds the bot token.
func (c *Client) call(ctx context.Context, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("telegram: %s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		// The URL may be the culprit, so the error is not passed on.
		return fmt.Errorf("telegram: %s: invalid request; check the bot token", method)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return fmt.Errorf("telegram: %s: %w", method, err)
	}
	defer resp.Body.Close()

	var r struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponse)).Decode(&r); err != nil {
		return fmt.Errorf("telegram: %s: unexpected response, status %d", method, resp.StatusCode)
	}
	if !r.OK {
		if r.Description == "" {
			r.Description = fmt.Sprintf("status %d", resp.StatusCode)
		}
		return &apiError{method: method, description: r.Description, retryAfter: time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	if out != nil {
		if err := json.Unmarshal(r.Result, out); err != nil {
			return fmt.Errorf("telegram: %s: decoding the result: %w", method, err)
		}
	}
	return nil
}

func link(href, text string) string {
	return `<a href="` + esc(href) + `">` + esc(text) + `</a>`
}

func esc(s string) string {
	return html.EscapeString(s)
}

// attributes lists the values of attrs, e.g. "Preto · 1 TB".
func attributes(attrs []shop.Attribute) string {
	values := make([]string, len(attrs))
	for i, a := range attrs {
		values[i] = a.Value
	}
	return strings.Join(values, " · ")
}

func count(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// shorten returns s, cut to n characters with an ellipsis if it is longer.
func shorten(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
