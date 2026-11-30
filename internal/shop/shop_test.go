package shop

import (
	"bytes"
	"cmp"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// fakeShops answers requests with the pages of testdata, by URL, and
// records the requests.
type fakeShops struct {
	t     *testing.T
	pages map[string]fakePage
	// first holds pages answered before those of pages, once each, in
	// order, by URL.
	first map[string][]fakePage

	mu       sync.Mutex
	requests []*http.Request
}

type fakePage struct {
	file string
	// body is answered when there is no file.
	body   []byte
	status int
	header http.Header
}

func (f *fakeShops) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	u := req.URL.String()
	p, ok := f.pages[u]
	if q := f.first[u]; len(q) > 0 {
		p, ok = q[0], true
		f.first[u] = q[1:]
	}
	f.mu.Unlock()

	if !ok {
		p = fakePage{status: http.StatusNotFound}
	}
	body := p.body
	if p.file != "" {
		var err error
		if body, err = os.ReadFile(filepath.Join("testdata", p.file)); err != nil {
			f.t.Fatal(err)
		}
	}
	status := p.status
	if status == 0 {
		status = http.StatusOK
	}
	header := p.header
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    req,
	}, nil
}

// urls returns the URLs requested, in order.
func (f *fakeShops) urls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var urls []string
	for _, r := range f.requests {
		urls = append(urls, r.URL.String())
	}
	return urls
}

func newTestReader(t *testing.T, pages map[string]fakePage) (*Reader, *fakeShops) {
	t.Helper()
	f := &fakeShops{t: t, pages: pages}
	return NewReader(NewFetcher(f, 0)), f
}

const (
	iphoneURL   = "https://www.amazon.es/dp/B0HJBHVVM2"
	iphoneOther = "https://www.amazon.es/dp/B0HJCT76CB"
	zeldaURL    = "https://www.amazon.es/dp/B0HJ8K5MDK"
	zeldaOffers = "https://www.amazon.es/gp/product/ajax/aodAjaxMain/?asin=B0HJ8K5MDK&pc=dp"
)

func eur(cents int64) Money {
	return Money{Cents: cents, Currency: "EUR"}
}

func TestReadAmazonVariant(t *testing.T) {
	r, f := newTestReader(t, map[string]fakePage{iphoneURL: {file: "amazon_variant.html"}})

	// The link the user shared, with its tracking parameters.
	page, err := r.Read(t.Context(), "https://www.amazon.es/-/pt/dp/B0HJBHVVM2?crid=AH5FRSN1JYUA&keywords=iphone&th=1")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.urls(); !slices.Equal(got, []string{iphoneURL}) {
		t.Errorf("requested %v, want only the product page, without the offer list", got)
	}
	want := Page{
		Selected: 0,
		Items: []Item{
			{
				ID:         "B0HJBHVVM2",
				Name:       "Apple iPhone 18 Pro MAX 1 TB - preto",
				URL:        iphoneURL,
				ImageURL:   "https://m.media-amazon.com/images/I/71XAgzQqEpL._AC_SL1500_.jpg",
				Attributes: []Attribute{{"Cor", "Preto"}, {"Tamanho", "1 TB"}},
				Offers:     []Offer{{Price: eur(233700), Availability: InStock}},
			},
			{
				ID: "B0HJ9QM8HQ", URL: "https://www.amazon.es/dp/B0HJ9QM8HQ", Partial: true,
				Attributes: []Attribute{{"Cor", "Azul glacial"}, {"Tamanho", "256 GB"}},
			},
			{
				ID: "B0HJBBZZQZ", URL: "https://www.amazon.es/dp/B0HJBBZZQZ", Partial: true,
				Attributes: []Attribute{{"Cor", "Preto"}, {"Tamanho", "256 GB"}},
			},
		},
	}
	if !reflect.DeepEqual(page, want) {
		t.Errorf("page =\n%+v\nwant\n%+v", page, want)
	}

	if _, err := page.Item("B0HJ9QM8HQ"); !errors.Is(err, ErrVariant) {
		t.Errorf("Item of a variant only named = %v, want ErrVariant", err)
	}
	if it, err := page.Item("B0HJBHVVM2"); err != nil || it.Name != want.Items[0].Name {
		t.Errorf("Item of the variant shown = %v, %v", it.Name, err)
	}
}

// Amazon shows a default variant for the link of a product rather than of
// one of its variants: that must not pass for the one asked for.
func TestReadAmazonParent(t *testing.T) {
	r, _ := newTestReader(t, map[string]fakePage{iphoneOther: {file: "amazon_parent.html"}})

	page, err := r.Read(t.Context(), iphoneOther)
	if err != nil {
		t.Fatal(err)
	}
	if page.Selected != -1 {
		t.Errorf("Selected = %d, want -1: the link chose no variant", page.Selected)
	}
	if page.Items[0].ID != "B0HJ9QM8HQ" || len(page.Items) != 3 {
		t.Errorf("items = %+v, want the default variant shown, then its 2 siblings", page.Items)
	}
	if _, err := page.Item("B0HJCT76CB"); !errors.Is(err, ErrVariant) {
		t.Errorf("Item of the product linked to = %v, want ErrVariant", err)
	}
}

func TestReadAmazonOtherStores(t *testing.T) {
	r, f := newTestReader(t, map[string]fakePage{
		zeldaURL:    {file: "amazon_other_store.html"},
		zeldaOffers: {file: "amazon_offers.html"},
	})

	page, err := r.Read(t.Context(), "https://www.amazon.es/La-leyenda-Zelda/dp/B0HJ8K5MDK/ref=sr_1_2?keywords=zelda")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.urls(); !slices.Equal(got, []string{zeldaURL, zeldaOffers}) {
		t.Errorf("requested %v, want the page, then its offer list", got)
	}
	f.mu.Lock()
	referer := f.requests[1].Header.Get("Referer")
	f.mu.Unlock()
	if referer != zeldaURL {
		t.Errorf("the offer list was asked for with Referer %q, want %q", referer, zeldaURL)
	}

	item, err := page.Item("B0HJ8K5MDK")
	if err != nil {
		t.Fatal(err)
	}
	// Not the used offer, nor those of sellers other than Amazon, even when
	// Amazon ships them.
	want := []Offer{
		{Price: eur(7235), Availability: InStock, Seller: "Amazon UK"},
		{Price: eur(7499), Availability: InStock},
	}
	if !reflect.DeepEqual(item.Offers, want) {
		t.Errorf("offers = %+v, want %+v", item.Offers, want)
	}
	if len(item.Attributes) != 0 || len(page.Items) != 1 || page.Selected != 0 {
		t.Errorf("page = %+v, want a single product without variants", page)
	}
}

func TestReadAmazonNotSoldByAmazon(t *testing.T) {
	for _, tc := range []struct {
		name, file string
	}{
		{"out of stock", "amazon_out_of_stock.html"},
		// Sold by someone else, even if Amazon ships it.
		{"fulfilled by Amazon", "amazon_fulfilled.html"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asin := "B09B8X9RGM"
			if tc.name == "fulfilled by Amazon" {
				asin = "B0CASE0001"
			}
			r, f := newTestReader(t, map[string]fakePage{
				"https://www.amazon.es/dp/" + asin:                                           {file: tc.file},
				"https://www.amazon.es/gp/product/ajax/aodAjaxMain/?asin=" + asin + "&pc=dp": {file: "amazon_offers_others.html"},
			})
			page, err := r.Read(t.Context(), "https://www.amazon.es/dp/"+asin)
			if err != nil {
				t.Fatal(err)
			}
			item, err := page.Item(asin)
			if err != nil {
				t.Fatal(err)
			}
			if len(item.Offers) != 0 {
				t.Errorf("offers = %+v, want none", item.Offers)
			}
			if n := len(f.urls()); n != 2 {
				t.Errorf("%d requests, want 2: the page and its offer list", n)
			}
		})
	}
}

func TestReadAmazonErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		link string
		page fakePage
		want error
	}{
		{"challenge", iphoneURL, fakePage{file: "amazon_challenge.html", status: http.StatusAccepted}, ErrBlocked},
		{"gone", iphoneURL, fakePage{status: http.StatusNotFound}, ErrGone},
		{"no product", iphoneURL, fakePage{file: "unifi.html"}, ErrNoProduct},
		{"no ASIN", "https://www.amazon.es/s?k=iphone", fakePage{}, ErrNoProduct},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newTestReader(t, map[string]fakePage{iphoneURL: tc.page})
			if _, err := r.Read(t.Context(), tc.link); !errors.Is(err, tc.want) {
				t.Errorf("Read = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReadStructured(t *testing.T) {
	const (
		unifiLink = "https://eu.store.ui.com/eu/en/category/door-access-intercoms/products/ua-intercom-viewer"
		mauserURL = "https://mauser.pt/095-3179/shelly-pro-dimmer-2pm"
	)
	pages := map[string]fakePage{
		unifiLink: {file: "unifi.html"},
		unifiLink + "?variant=ua-intercom-viewer-3": {file: "unifi.html"},
		mauserURL:                      {file: "mauser.html"},
		"https://shop.test/cloudflare": {file: "cloudflare.html", status: http.StatusForbidden, header: http.Header{"Cf-Mitigated": {"challenge"}}},
		"https://shop.test/no-data":    {file: "amazon_variant.html"},
	}

	t.Run("variants", func(t *testing.T) {
		r, _ := newTestReader(t, pages)
		page, err := r.Read(t.Context(), unifiLink)
		if err != nil {
			t.Fatal(err)
		}
		want := Page{Selected: -1, Items: []Item{
			{
				ID: "UA-Intercom-Viewer", Name: "Access Intercom Viewer / Single Unit",
				URL:        "https://eu.store.ui.com/eu/en/products/ua-intercom-viewer?variant=ua-intercom-viewer",
				ImageURL:   "https://cdn.ecomm.ui.com/products/viewer-1.png",
				Attributes: []Attribute{{"Variant", "Single Unit"}},
				Offers:     []Offer{{Price: eur(13900), Availability: OutOfStock}},
			},
			{
				ID: "UA-Intercom-Viewer-3", Name: "Access Intercom Viewer / 3-Pack",
				URL:        "https://eu.store.ui.com/eu/en/products/ua-intercom-viewer?variant=ua-intercom-viewer-3",
				ImageURL:   "https://cdn.ecomm.ui.com/products/viewer.png",
				Attributes: []Attribute{{"Variant", "3-Pack"}},
				Offers:     []Offer{{Price: eur(40500), Availability: InStock}},
			},
		}}
		if !reflect.DeepEqual(page, want) {
			t.Errorf("page =\n%+v\nwant\n%+v", page, want)
		}
	})

	t.Run("variant chosen by the link", func(t *testing.T) {
		r, _ := newTestReader(t, pages)
		page, err := r.Read(t.Context(), unifiLink+"?variant=ua-intercom-viewer-3")
		if err != nil {
			t.Fatal(err)
		}
		if page.Selected != 1 {
			t.Errorf("Selected = %d, want 1, the 3-Pack", page.Selected)
		}
	})

	t.Run("single product", func(t *testing.T) {
		r, _ := newTestReader(t, pages)
		page, err := r.Read(t.Context(), mauserURL)
		if err != nil {
			t.Fatal(err)
		}
		// The current price, not the one struck through.
		want := Page{Selected: 0, Items: []Item{{
			ID:       "095-3179",
			Name:     "Shelly Pro Dimmer 2PM - Módulo controlador Dimmer inteligente para calha DIN de 2 canais 2x200W",
			URL:      mauserURL,
			ImageURL: "https://mauser.pt/images/095-3179.jpg",
			Offers:   []Offer{{Price: eur(5183), Availability: InStock}},
		}}}
		if !reflect.DeepEqual(page, want) {
			t.Errorf("page =\n%+v\nwant\n%+v", page, want)
		}
	})

	t.Run("blocked", func(t *testing.T) {
		r, _ := newTestReader(t, pages)
		if _, err := r.Read(t.Context(), "https://shop.test/cloudflare"); !errors.Is(err, ErrBlocked) {
			t.Errorf("Read = %v, want ErrBlocked", err)
		}
	})

	t.Run("no data", func(t *testing.T) {
		r, _ := newTestReader(t, pages)
		if _, err := r.Read(t.Context(), "https://shop.test/no-data"); !errors.Is(err, ErrNoProduct) {
			t.Errorf("Read = %v, want ErrNoProduct", err)
		}
	})
}

func TestReadInvalidURL(t *testing.T) {
	r, f := newTestReader(t, nil)
	for _, link := range []string{"", "amazon.es/dp/B0HJBHVVM2", "ftp://shop.test/x", "https://"} {
		if _, err := r.Read(t.Context(), link); err == nil || !strings.Contains(err.Error(), "not a web address") {
			t.Errorf("Read(%q) = %v, want an invalid address", link, err)
		}
	}
	if n := len(f.urls()); n != 0 {
		t.Errorf("%d requests sent, want none", n)
	}
}

func TestFetcherSpacesRequestsByHost(t *testing.T) {
	const gap = 80 * time.Millisecond
	f := &fakeShops{t: t, pages: map[string]fakePage{
		"https://a.test/1": {file: "mauser.html"},
		"https://a.test/2": {file: "mauser.html"},
		"https://b.test/1": {file: "mauser.html"},
	}}
	fetcher := NewFetcher(f, gap)
	get := func(raw string) time.Duration {
		u, _ := ParseURL(raw)
		start := time.Now()
		if _, _, err := fetcher.Get(t.Context(), u, ""); err != nil {
			t.Fatal(err)
		}
		return time.Since(start)
	}

	get("https://a.test/1")
	if d := get("https://b.test/1"); d >= gap {
		t.Errorf("a request to another host waited %v", d)
	}
	if d := get("https://a.test/2"); d < gap/2 {
		t.Errorf("a second request to the same host waited %v, want about %v", d, gap)
	}
}

func TestFetcherSendsBrowserHeaders(t *testing.T) {
	f := &fakeShops{t: t, pages: map[string]fakePage{
		"https://a.test/1": {file: "mauser.html"},
	}}
	fetcher := NewFetcher(f, 0)
	u, _ := ParseURL("https://a.test/1")
	for _, referer := range []string{"", "https://a.test/product", "https://b.test/"} {
		if _, _, err := fetcher.Get(t.Context(), u, referer); err != nil {
			t.Fatal(err)
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.requests[0].Header
	if !strings.Contains(h.Get("User-Agent"), "Chrome/142") || !strings.Contains(h.Get("sec-ch-ua"), `"Google Chrome";v="142"`) {
		t.Errorf("User-Agent %q and sec-ch-ua %q, want the same Chrome", h.Get("User-Agent"), h.Get("sec-ch-ua"))
	}
	// Go's own "gzip" alone gets Amazon's bot check.
	if got := h.Get("Accept-Encoding"); got != "gzip, deflate, br, zstd" {
		t.Errorf("Accept-Encoding = %q, want a browser's", got)
	}
	if h.Get("Accept-Language") == "" || h.Get("Sec-Fetch-Mode") != "navigate" || h.Get("Referer") != "" {
		t.Errorf("headers = %v, want a browser's navigation", h)
	}
	for i, want := range []string{"none", "same-origin", "cross-site"} {
		if got := f.requests[i].Header.Get("Sec-Fetch-Site"); got != want {
			t.Errorf("request %d: Sec-Fetch-Site = %q, want %q", i, got, want)
		}
	}
}

func TestFetcherDecodes(t *testing.T) {
	page := []byte("<html><body>página €</body></html>")
	compress := func(w io.WriteCloser, buf *bytes.Buffer) []byte {
		t.Helper()
		if _, err := w.Write(page); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	encoded := map[string][]byte{"": page, "identity": page}
	var b bytes.Buffer
	encoded["gzip"] = compress(gzip.NewWriter(&b), &b)
	b = bytes.Buffer{}
	encoded["deflate"] = compress(zlib.NewWriter(&b), &b)
	b = bytes.Buffer{}
	fw, _ := flate.NewWriter(&b, flate.DefaultCompression)
	encoded["raw deflate"] = compress(fw, &b)
	b = bytes.Buffer{}
	encoded["br"] = compress(brotli.NewWriter(&b), &b)
	b = bytes.Buffer{}
	zw, _ := zstd.NewWriter(&b)
	encoded["zstd"] = compress(zw, &b)

	for name, body := range encoded {
		t.Run(cmp.Or(name, "none"), func(t *testing.T) {
			encoding := strings.TrimPrefix(name, "raw ")
			f := &fakeShops{t: t, pages: map[string]fakePage{
				"https://a.test/": {body: body, header: http.Header{"Content-Encoding": {encoding}}},
			}}
			u, _ := ParseURL("https://a.test/")
			got, _, err := NewFetcher(f, 0).Get(t.Context(), u, "")
			if err != nil || !bytes.Equal(got, page) {
				t.Errorf("Get = %q, %v, want %q", got, err, page)
			}
		})
	}

	t.Run("too large", func(t *testing.T) {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		if _, err := w.Write(make([]byte, maxPage+1)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		f := &fakeShops{t: t, pages: map[string]fakePage{
			"https://a.test/": {body: b.Bytes(), header: http.Header{"Content-Encoding": {"gzip"}}},
		}}
		u, _ := ParseURL("https://a.test/")
		if _, _, err := NewFetcher(f, 0).Get(t.Context(), u, ""); err == nil || !strings.Contains(err.Error(), "larger than") {
			t.Errorf("Get of %d bytes = %v, want too large", maxPage+1, err)
		}
	})

	t.Run("unknown", func(t *testing.T) {
		f := &fakeShops{t: t, pages: map[string]fakePage{
			"https://a.test/": {body: page, header: http.Header{"Content-Encoding": {"compress"}}},
		}}
		u, _ := ParseURL("https://a.test/")
		if _, _, err := NewFetcher(f, 0).Get(t.Context(), u, ""); err == nil {
			t.Error("Get of an unknown encoding succeeded")
		}
	})
}

// Amazon's bot check may be a button to go on shopping, which sets the
// cookies that let the requests after it through.
func TestFetcherContinuesShopping(t *testing.T) {
	const click = "https://www.amazon.es/errors_page/validateCaptcha?amzn=dGVzdC10b2tlbi0xMjM0NQ%3D%3D&amzn-r=%2F&field-keywords=ABCDEF"
	continuePage := fakePage{file: "amazon_continue.html"}

	t.Run("let through", func(t *testing.T) {
		r, f := newTestReader(t, map[string]fakePage{
			iphoneURL: {file: "amazon_variant.html"},
			click:     {status: http.StatusAccepted, body: []byte("<html></html>")},
		})
		f.first = map[string][]fakePage{iphoneURL: {continuePage}}
		page, err := r.Read(t.Context(), iphoneURL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := page.Item("B0HJBHVVM2"); err != nil {
			t.Error(err)
		}
		if got := f.urls(); !slices.Equal(got, []string{iphoneURL, click, iphoneURL}) {
			t.Errorf("requested %v, want the page, the button, then the page again", got)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if h := f.requests[1].Header; h.Get("Referer") != iphoneURL || h.Get("Sec-Fetch-Site") != "same-origin" {
			t.Errorf("the button was clicked with Referer %q and Sec-Fetch-Site %q, want from the page", h.Get("Referer"), h.Get("Sec-Fetch-Site"))
		}
	})

	t.Run("checked again", func(t *testing.T) {
		r, f := newTestReader(t, map[string]fakePage{
			iphoneURL: continuePage,
			click:     {status: http.StatusAccepted},
		})
		if _, err := r.Read(t.Context(), iphoneURL); !errors.Is(err, ErrBlocked) {
			t.Errorf("Read = %v, want ErrBlocked", err)
		}
		if n := len(f.urls()); n != 3 {
			t.Errorf("%d requests, want 3: the button is clicked once", n)
		}
	})

	t.Run("captcha", func(t *testing.T) {
		r, f := newTestReader(t, map[string]fakePage{iphoneURL: {file: "amazon_captcha.html"}})
		if _, err := r.Read(t.Context(), iphoneURL); !errors.Is(err, ErrBlocked) {
			t.Errorf("Read = %v, want ErrBlocked", err)
		}
		if n := len(f.urls()); n != 1 {
			t.Errorf("%d requests, want 1: a captcha is not to be solved", n)
		}
	})
}

func TestParseAmount(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
	}{
		{"51.83", 5183},
		{"139", 13900},
		{"2337.00", 233700},
		{"1.299,99 €", 129999},
		{"1,299.99", 129999},
		{"2 337,00 €", 233700},
		{"€1,071.50", 107150},
		{"1.299", 129900},
		{"1.299.000", 129900000},
		{"12,5", 1250},
		{"72,", 7200},
		{"EUR 9.90", 990},
	} {
		got, err := ParseAmount(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseAmount(%q) = %d, %v, want %d", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{"", "free", "-5", "1.2345", "1,299.999", "12/5"} {
		if got, err := ParseAmount(in); err == nil {
			t.Errorf("ParseAmount(%q) = %d, want an error", in, got)
		}
	}
}

func TestMoneyString(t *testing.T) {
	for _, tc := range []struct {
		m    Money
		want string
	}{
		{eur(233700), "€2,337.00"},
		{eur(5), "€0.05"},
		{Money{Cents: 123456789, Currency: "GBP"}, "£1,234,567.89"},
		{Money{Cents: 990, Currency: "CHF"}, "9.90 CHF"},
		{Money{}, ""},
	} {
		if got := tc.m.String(); got != tc.want {
			t.Errorf("%+v.String() = %q, want %q", tc.m, got, tc.want)
		}
	}
}

func TestShop(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.amazon.es/dp/B0HJBHVVM2": "amazon.es",
		"https://eu.store.ui.com/eu/en/x":     "eu.store.ui.com",
		"https://MAUSER.pt/095-3179/x":        "mauser.pt",
	} {
		if got := Shop(in); got != want {
			t.Errorf("Shop(%q) = %q, want %q", in, got, want)
		}
	}
}
