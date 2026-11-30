package shop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

const (
	// userAgent is a desktop Chrome: shops serve bots, and clients they
	// can't place, a challenge or a stripped-down page instead.
	userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36"
	// acceptLanguage makes Amazon name the variants' traits in Portuguese,
	// as on the user's own browser.
	acceptLanguage = "pt-PT,pt;q=0.9,en;q=0.8"

	// maxPage bounds the size of a page: Amazon's are about 2 MB.
	maxPage = 16 << 20
	// requestTimeout bounds a request, from sending it to reading the page.
	requestTimeout = 45 * time.Second
)

// DefaultGap is the least time between two requests to the same host. Shops
// answer a burst of requests with a challenge; a few seconds apart, Amazon
// answered every request tried.
const DefaultGap = 5 * time.Second

// blockMarkers are in the pages of the challenges and captchas that shops
// answer bots with, and in no product page: Amazon's, then Cloudflare's,
// which also sets a cf-mitigated header.
var blockMarkers = [][]byte{
	[]byte("bm-verify"),
	[]byte("triggerInterstitialChallenge"),
	[]byte("/errors/validateCaptcha"),
	[]byte("<title>Just a moment...</title>"),
}

// StatusError reports a response with an unexpected status.
type StatusError struct {
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("unexpected status %d", e.StatusCode)
}

// Fetcher gets pages as a browser would: with a browser's headers, and the
// cookies each shop set before. It spaces the requests to the same host.
type Fetcher struct {
	http *http.Client
	gap  time.Duration

	mu    sync.Mutex
	hosts map[string]*host
}

// host takes turns at sending requests to a host.
type host struct {
	// turn holds a token while a request is under way.
	turn chan struct{}
	// last is when the last request ended. It is only accessed while holding
	// the token.
	last time.Time
}

// NewFetcher returns a Fetcher that sends its requests through transport, at
// least gap apart for each host.
func NewFetcher(transport http.RoundTripper, gap time.Duration) *Fetcher {
	// Only fails on invalid options.
	jar, _ := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	return &Fetcher{
		http:  &http.Client{Transport: transport, Jar: jar, Timeout: requestTimeout},
		gap:   gap,
		hosts: map[string]*host{},
	}
}

// Get returns the page at u, as reached after any redirect. referer, when
// not empty, is the page that would have led there. It returns ErrBlocked
// when the shop answers with a challenge, and ErrGone when the page doesn't
// exist.
func (f *Fetcher) Get(ctx context.Context, u *url.URL, referer string) ([]byte, *url.URL, error) {
	h := f.host(u.Host)
	select {
	case h.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() {
		h.last = time.Now()
		<-h.turn
	}()
	if err := sleep(ctx, time.Until(h.last.Add(f.gap))); err != nil {
		return nil, nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", acceptLanguage)
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}

	resp, err := f.http.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			// The URL is the caller's: it adds it if it wants.
			return nil, nil, ue.Err
		}
		return nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPage+1))
	if err != nil {
		return nil, nil, fmt.Errorf("reading the page: %w", err)
	}
	switch {
	case resp.Header.Get("cf-mitigated") == "challenge", isChallenge(body):
		return nil, nil, ErrBlocked
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusGone:
		return nil, nil, ErrGone
	case resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusTooManyRequests:
		return nil, nil, fmt.Errorf("%w (status %d)", ErrBlocked, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, nil, &StatusError{StatusCode: resp.StatusCode}
	case len(body) > maxPage:
		return nil, nil, fmt.Errorf("the page is larger than %d MB", maxPage>>20)
	}
	return body, resp.Request.URL, nil
}

func (f *Fetcher) host(name string) *host {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.hosts[name]
	if !ok {
		h = &host{turn: make(chan struct{}, 1)}
		f.hosts[name] = h
	}
	return h
}

func isChallenge(body []byte) bool {
	for _, m := range blockMarkers {
		if bytes.Contains(body, m) {
			return true
		}
	}
	return false
}

// sleep waits for d, or until ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
