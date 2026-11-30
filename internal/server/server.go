// Package server serves the web UI where products are added and followed,
// and the JSON API behind it.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rrvieira/pricehawk/internal/checker"
	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/settings"
	"github.com/rrvieira/pricehawk/internal/shop"
	"github.com/rrvieira/pricehawk/internal/store"
	"github.com/rrvieira/pricehawk/internal/telegram"
	"github.com/rrvieira/pricehawk/internal/watchlist"
)

// maxBody bounds the size of request bodies.
const maxBody = 64 << 10

// Products is the list of products watched.
type Products interface {
	List(ctx context.Context) ([]watchlist.Listed, error)
	Preview(ctx context.Context, rawURL string) (shop.Page, error)
	Add(ctx context.Context, rawURL, itemID string, w product.Watch, interval time.Duration) (product.Product, error)
	Update(ctx context.Context, id int64, ch watchlist.Change) (product.Product, error)
	Delete(ctx context.Context, id int64) error
}

// Checker checks the products, on demand too.
type Checker interface {
	Check(ctx context.Context, id int64) (product.Product, error)
	Status() checker.Status
}

// SettingsService keeps the settings, and puts changes to them into effect.
type SettingsService interface {
	Settings() settings.Settings
	// UpdateSettings changes the settings to s, as settings.Settings.Update
	// does, and returns them as saved. It returns settings.Problems, and
	// changes nothing, when s cannot be used.
	UpdateSettings(ctx context.Context, s settings.Settings) (settings.Settings, error)
	// TestTelegram sends a test message as t says, with the saved bot token
	// when t has none. It returns settings.Problems when t cannot be used.
	TestTelegram(ctx context.Context, t settings.Telegram) error
	// TelegramChats returns the chats the bot with the given token, or the
	// saved one when empty, got messages from lately.
	TelegramChats(ctx context.Context, token string) ([]telegram.Chat, error)
}

// Services are what the API relies on.
type Services struct {
	Products Products
	Checker  Checker
	Settings SettingsService
}

type server struct {
	Services
	logger *slog.Logger
}

// New returns the handler of the web UI and of its API, which relies on svc.
// assets holds the built UI and must contain index.html.
func New(svc Services, assets fs.FS, logger *slog.Logger) (http.Handler, error) {
	ui, err := spa(assets)
	if err != nil {
		return nil, err
	}
	s := &server{Services: svc, logger: logger}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/products", s.list)
	mux.HandleFunc("POST /api/products", s.add)
	mux.HandleFunc("POST /api/products/preview", s.preview)
	mux.HandleFunc("PUT /api/products/{id}", s.update)
	mux.HandleFunc("DELETE /api/products/{id}", s.delete)
	mux.HandleFunc("POST /api/products/{id}/check", s.check)
	mux.HandleFunc("GET /api/settings", s.settings)
	mux.HandleFunc("PUT /api/settings", s.updateSettings)
	mux.HandleFunc("POST /api/settings/telegram/test", s.testTelegram)
	mux.HandleFunc("POST /api/settings/telegram/chats", s.telegramChats)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		mux.HandleFunc(method+" /api/", func(w http.ResponseWriter, r *http.Request) {
			writeError(w, http.StatusNotFound, "not found")
		})
	}
	mux.Handle("GET /", ui)

	return withHeaders(mux), nil
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	st := s.Checker.Status()
	resp := statusJSON{Configured: st.Configured, Checking: st.Checking}
	if !st.Next.IsZero() {
		resp.Next = &st.Next
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) list(w http.ResponseWriter, r *http.Request) {
	listed, err := s.Products.List(r.Context())
	if err != nil {
		s.logger.Error("listing products", "error", err)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	products := make([]productJSON, len(listed))
	for i, l := range listed {
		products[i] = toProductJSON(l.Product, l.History)
	}
	writeJSON(w, http.StatusOK, map[string]any{"products": products})
}

// preview reads a product page, which tells whether pricehawk can follow
// it, before it is added.
func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if _, err := shop.ParseURL(req.URL); err != nil {
		writeProblems(w, map[string]string{"url": "Enter the address of a product page, starting with https://"})
		return
	}
	page, err := s.Products.Preview(r.Context(), req.URL)
	if err != nil {
		s.writeReadError(w, r, "previewing", err)
		return
	}
	resp := previewJSON{Shop: shop.Shop(req.URL), Selected: page.Selected, Items: make([]itemJSON, len(page.Items))}
	for i, it := range page.Items {
		resp.Items[i] = toItemJSON(it)
	}
	writeJSON(w, http.StatusOK, resp)
}

// addRequest asks to watch a variant of a product.
type addRequest struct {
	URL    string `json:"url"`
	ItemID string `json:"itemId"`
	watchRequest
}

// watchRequest is what is set of a product.
type watchRequest struct {
	Watch product.Watch `json:"watch"`
	// IntervalMinutes is 0 for the default of the settings.
	IntervalMinutes int  `json:"intervalMinutes"`
	Paused          bool `json:"paused"`
}

// problems tells what is wrong with req, by field.
func (req watchRequest) problems() map[string]string {
	p := map[string]string{}
	if !req.Watch.Stock && !req.Watch.Price {
		p["watch"] = "Choose what to be told about"
	}
	if req.Watch.Target < 0 {
		p["watch.target"] = "Enter a price, or leave it empty for any drop"
	}
	if req.IntervalMinutes != 0 {
		if msg := settings.IntervalProblem(req.IntervalMinutes); msg != "" {
			p["intervalMinutes"] = msg
		}
	}
	return p
}

func (s *server) add(w http.ResponseWriter, r *http.Request) {
	var req addRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if p := req.problems(); len(p) > 0 {
		writeProblems(w, p)
		return
	}
	interval := time.Duration(req.IntervalMinutes) * time.Minute
	p, err := s.Products.Add(r.Context(), req.URL, req.ItemID, req.Watch, interval)
	switch {
	case errors.Is(err, store.ErrDuplicate):
		writeError(w, http.StatusConflict, "This product is watched already")
		return
	case err != nil:
		s.writeReadError(w, r, "adding a product", err)
		return
	}
	s.logger.Info("product added", "id", p.ID, "name", p.Name, "shop", p.Shop())
	writeJSON(w, http.StatusCreated, toProductJSON(p, nil))
}

func (s *server) update(w http.ResponseWriter, r *http.Request) {
	id, ok := productID(w, r)
	if !ok {
		return
	}
	var req watchRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if p := req.problems(); len(p) > 0 {
		writeProblems(w, p)
		return
	}
	p, err := s.Products.Update(r.Context(), id, watchlist.Change{
		Watch:    req.Watch,
		Interval: time.Duration(req.IntervalMinutes) * time.Minute,
		Paused:   req.Paused,
	})
	if s.writeProductError(w, "updating a product", id, err) {
		return
	}
	writeJSON(w, http.StatusOK, toProductJSON(p, nil))
}

func (s *server) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := productID(w, r)
	if !ok {
		return
	}
	if s.writeProductError(w, "deleting a product", id, s.Products.Delete(r.Context(), id)) {
		return
	}
	s.logger.Info("product deleted", "id", id)
	w.WriteHeader(http.StatusNoContent)
}

// check checks a product now, and replies once done with the product as
// checked, which tells how that went.
func (s *server) check(w http.ResponseWriter, r *http.Request) {
	id, ok := productID(w, r)
	if !ok {
		return
	}
	p, err := s.Checker.Check(r.Context(), id)
	switch {
	case errors.Is(err, checker.ErrNotConfigured):
		writeError(w, http.StatusConflict, "Set up Telegram in the settings first: products are only checked once their alerts can be sent")
		return
	case errors.Is(err, checker.ErrNotRunning):
		writeError(w, http.StatusServiceUnavailable, "pricehawk is shutting down")
		return
	case errors.Is(err, checker.ErrNotFound):
		err = watchlist.ErrNotFound
	}
	if s.writeProductError(w, "checking a product", id, err) {
		return
	}
	writeJSON(w, http.StatusOK, toProductJSON(p, nil))
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, settingsToJSON(s.Settings.Settings()))
}

// updateSettings replaces the settings. Those left out of the request keep
// their values, as does the bot token left empty.
func (s *server) updateSettings(w http.ResponseWriter, r *http.Request) {
	next, _ := s.Settings.Settings().Redacted()
	if !decodeBody(w, r, &next) {
		return
	}
	saved, err := s.Settings.UpdateSettings(r.Context(), next)
	if problems, ok := settings.AsProblems(err); ok {
		writeProblems(w, problems)
		return
	}
	if err != nil {
		s.logger.Error("saving settings", "error", err)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, settingsToJSON(saved))
}

// testTelegram sends a test message as the request says, which tells
// whether the alerts arrive.
func (s *server) testTelegram(w http.ResponseWriter, r *http.Request) {
	var t settings.Telegram
	if !decodeBody(w, r, &t) {
		return
	}
	err := s.Settings.TestTelegram(r.Context(), t)
	if problems, ok := settings.AsProblems(err); ok {
		writeProblems(w, problems)
		return
	}
	if err != nil {
		s.logger.Warn("sending a test message", "error", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// telegramChats lists the chats the bot got messages from lately, and their
// topics, to find their IDs.
func (s *server) telegramChats(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	chats, err := s.Settings.TelegramChats(r.Context(), strings.TrimSpace(req.Token))
	if problems, ok := settings.AsProblems(err); ok {
		writeProblems(w, problems)
		return
	}
	if err != nil {
		s.logger.Warn("listing Telegram chats", "error", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if chats == nil {
		chats = []telegram.Chat{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"chats": chats})
}

// writeReadError replies with what kept a product page from being read.
func (s *server) writeReadError(w http.ResponseWriter, r *http.Request, doing string, err error) {
	if r.Context().Err() != nil {
		return
	}
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, shop.ErrVariant):
		status = http.StatusUnprocessableEntity
	case errors.Is(err, shop.ErrNoProduct), errors.Is(err, shop.ErrGone):
		status = http.StatusUnprocessableEntity
	}
	s.logger.Warn(doing, "error", err)
	writeJSON(w, status, map[string]string{"error": capitalize(err.Error()), "problem": string(product.ProblemOf(err))})
}

// writeProductError replies with err, if not nil, and reports whether it
// did.
func (s *server) writeProductError(w http.ResponseWriter, doing string, id int64, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, watchlist.ErrNotFound):
		writeError(w, http.StatusNotFound, fmt.Sprintf("No product %d", id))
	default:
		s.logger.Error(doing, "id", id, "error", err)
		writeError(w, http.StatusInternalServerError, err.Error())
	}
	return true
}

// productID returns the product ID in the path of r. When it is invalid, it
// replies with an error and returns false.
func productID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid product ID")
		return 0, false
	}
	return id, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// A failed write means the client went away: there is nothing to do.
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeProblems replies that the request has problems, by field.
func writeProblems(w http.ResponseWriter, problems map[string]string) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"error":    "Some fields are missing or invalid",
		"problems": problems,
	})
}

// decodeBody decodes the JSON body of r into v. When it can't, it replies with
// an error and returns false.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	// Browsers send JSON to another site only if CORS, which pricehawk
	// doesn't allow, lets them: other sites can't make these requests.
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "expected a JSON body")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// spa serves the built web UI. Paths that aren't files in assets get
// index.html, so the UI can route /settings itself.
func spa(assets fs.FS) (http.Handler, error) {
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, fmt.Errorf("server: loading the web UI: %w", err)
	}
	files := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if info, err := fs.Stat(assets, name); err == nil && info.Mode().IsRegular() && name != "index.html" {
			if strings.HasPrefix(name, "assets/") {
				// Vite names assets after their content.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	}), nil
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
