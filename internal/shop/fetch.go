package shop

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

// The requests are those of a desktop Chrome, down to the headers it sends
// on its own: shops serve bots, and clients they can't place, a challenge or
// a stripped-down page instead. Keep the version the same in all of them.
const (
	userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36"
	secCHUA   = `"Chromium";v="142", "Google Chrome";v="142", "Not_A Brand";v="99"`
	accept    = "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7"
	// acceptEncoding is set by hand, which makes the response ours to
	// decode. Left to Go, it is "gzip" alone, which no browser sends: from
	// 2026-11-30 Amazon answered it with its bot check nearly every time,
	// and let every request with a browser's list through.
	acceptEncoding = "gzip, deflate, br, zstd"
	// acceptLanguage makes Amazon name the variants' traits in Portuguese,
	// as on the user's own browser.
	acceptLanguage = "pt-PT,pt;q=0.9,en;q=0.8"

	// maxPage bounds the size of a page, once decoded: Amazon's are about
	// 2 MB.
	maxPage = 16 << 20
	// maxZstdWindow is the most memory a zstd response may need, as
	// RFC 9659 and browsers allow.
	maxZstdWindow = 8 << 20
	// requestTimeout bounds a request, from sending it to reading the page.
	requestTimeout = 45 * time.Second
)

// DefaultGap is the least time between two requests to the same host. Shops
// answer a burst of requests with a challenge; a few seconds apart, Amazon
// answered every request tried.
const DefaultGap = 5 * time.Second

// blockMarkers are in the pages of the challenges and captchas that shops
// answer bots with, and in no product page: Amazon's, then Cloudflare's,
// which also sets a cf-mitigated header. Amazon's captcha form has been
// sent to /errors/validateCaptcha and to /errors_page/validateCaptcha.
var blockMarkers = [][]byte{
	[]byte("bm-verify"),
	[]byte("triggerInterstitialChallenge"),
	[]byte("validateCaptcha"),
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
	defer func() { <-h.turn }()

	resp, err := f.do(ctx, h, u, referer)
	if err != nil {
		return nil, nil, err
	}
	if next := continueShopping(resp); next != nil {
		// Amazon's bot check without a captcha: a button to go on shopping,
		// whose cookies let the next requests through. Clicking it once is
		// enough; if the check comes back, the shop is blocking.
		if _, err := f.do(ctx, h, next, resp.url.String()); err != nil {
			return nil, nil, err
		}
		if resp, err = f.do(ctx, h, u, referer); err != nil {
			return nil, nil, err
		}
	}

	switch {
	case resp.header.Get("cf-mitigated") == "challenge", isChallenge(resp.body):
		return nil, nil, ErrBlocked
	case resp.status == http.StatusNotFound, resp.status == http.StatusGone:
		return nil, nil, ErrGone
	case resp.status == http.StatusForbidden, resp.status == http.StatusTooManyRequests:
		return nil, nil, fmt.Errorf("%w (status %d)", ErrBlocked, resp.status)
	case resp.status != http.StatusOK:
		return nil, nil, &StatusError{StatusCode: resp.status}
	}
	return resp.body, resp.url, nil
}

// response is what a request got: its page decoded, and its address after
// any redirect.
type response struct {
	status int
	header http.Header
	body   []byte
	url    *url.URL
}

// do sends a request to u for Get, once the gap since the last request to
// its host is over. The caller holds h's turn.
func (f *Fetcher) do(ctx context.Context, h *host, u *url.URL, referer string) (*response, error) {
	if err := sleep(ctx, time.Until(h.last.Add(f.gap))); err != nil {
		return nil, err
	}
	defer func() { h.last = time.Now() }()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	// A navigation: typed in when there is no referer, a link clicked on
	// the referer otherwise.
	site := "none"
	if referer != "" {
		req.Header.Set("Referer", referer)
		site = "cross-site"
		if r, err := url.Parse(referer); err == nil && r.Scheme == u.Scheme && r.Host == u.Host {
			site = "same-origin"
		}
	}
	for _, kv := range [][2]string{
		{"sec-ch-ua", secCHUA},
		{"sec-ch-ua-mobile", "?0"},
		{"sec-ch-ua-platform", `"macOS"`},
		{"Upgrade-Insecure-Requests", "1"},
		{"User-Agent", userAgent},
		{"Accept", accept},
		{"Sec-Fetch-Site", site},
		{"Sec-Fetch-Mode", "navigate"},
		{"Sec-Fetch-User", "?1"},
		{"Sec-Fetch-Dest", "document"},
		{"Accept-Encoding", acceptEncoding},
		{"Accept-Language", acceptLanguage},
		{"Priority", "u=0, i"},
	} {
		req.Header.Set(kv[0], kv[1])
	}

	resp, err := f.http.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			// The URL is the caller's: it adds it if it wants.
			return nil, ue.Err
		}
		return nil, err
	}
	defer resp.Body.Close()

	body, err := decode(resp.Body, resp.Header.Get("Content-Encoding"))
	if err != nil {
		return nil, fmt.Errorf("reading the page: %w", err)
	}
	return &response{status: resp.StatusCode, header: resp.Header, body: body, url: resp.Request.URL}, nil
}

// decode reads a response body sent with the given Content-Encoding, up to
// maxPage once decoded.
func decode(body io.Reader, encoding string) ([]byte, error) {
	var r io.Reader
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		r = body
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			return nil, err
		}
		r = zr
	case "deflate":
		// Meant to be zlib, but some servers send raw deflate, which
		// browsers read too.
		br := bufio.NewReader(body)
		head, _ := br.Peek(2)
		if len(head) == 2 && head[0]&0x0f == 8 && (uint16(head[0])<<8|uint16(head[1]))%31 == 0 {
			zr, err := zlib.NewReader(br)
			if err != nil {
				return nil, err
			}
			r = zr
		} else {
			r = flate.NewReader(br)
		}
	case "br":
		r = brotli.NewReader(body)
	case "zstd":
		zr, err := zstd.NewReader(body, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxZstdWindow))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		r = zr
	default:
		return nil, fmt.Errorf("unknown content encoding %q", encoding)
	}
	page, err := io.ReadAll(io.LimitReader(r, maxPage+1))
	if err != nil {
		return nil, err
	}
	if len(page) > maxPage {
		return nil, fmt.Errorf("the page is larger than %d MB", maxPage>>20)
	}
	return page, nil
}

// continueShopping returns the address that Amazon's "continue shopping"
// button leads to, when resp is that page: a captcha form whose fields are
// all hidden, sent by clicking the button. It returns nil for any other
// page, a captcha to solve included.
func continueShopping(resp *response) *url.URL {
	if !bytes.Contains(resp.body, []byte("validateCaptcha")) {
		return nil
	}
	doc, err := parseHTML(resp.body)
	if err != nil {
		return nil
	}
	form := find(doc, func(n *html.Node) bool {
		return n.Data == "form" && strings.Contains(attr(n, "action"), "validateCaptcha")
	})
	if form == nil || !strings.EqualFold(cmp.Or(attr(form, "method"), "get"), "get") {
		return nil
	}
	// In the form's order, as a browser sends it.
	var fields []string
	for _, in := range findAll(form, func(n *html.Node) bool { return n.Data == "input" }) {
		if !strings.EqualFold(attr(in, "type"), "hidden") {
			return nil
		}
		fields = append(fields, url.QueryEscape(attr(in, "name"))+"="+url.QueryEscape(attr(in, "value")))
	}
	next, err := resp.url.Parse(attr(form, "action"))
	if err != nil || next.Host != resp.url.Host {
		return nil
	}
	next.RawQuery = strings.Join(fields, "&")
	next.Fragment = ""
	return next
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
