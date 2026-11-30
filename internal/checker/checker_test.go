package checker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/shop"
	"github.com/rrvieira/pricehawk/internal/store"
)

var start = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

func eur(cents int64) shop.Money {
	return shop.Money{Cents: cents, Currency: "EUR"}
}

// fakeReader reads the pages it is given, by URL.
type fakeReader struct {
	mu    sync.Mutex
	pages map[string]shop.Page
	errs  map[string]error
	reads []string
}

func (f *fakeReader) Read(_ context.Context, rawURL string) (shop.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, rawURL)
	if err := f.errs[rawURL]; err != nil {
		return shop.Page{}, err
	}
	if p, ok := f.pages[rawURL]; ok {
		return p, nil
	}
	return shop.Page{}, shop.ErrGone
}

// offer has the page at rawURL show the item with the given ID with a
// single offer.
func (f *fakeReader) offer(rawURL, id string, price int64, a shop.Availability) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pages == nil {
		f.pages = map[string]shop.Page{}
	}
	f.pages[rawURL] = shop.Page{Items: []shop.Item{{ID: id, URL: rawURL, Offers: []shop.Offer{{Price: eur(price), Availability: a}}}}}
	delete(f.errs, rawURL)
}

func (f *fakeReader) fail(rawURL string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errs == nil {
		f.errs = map[string]error{}
	}
	f.errs[rawURL] = err
}

// fakeNotifier records what it is told. It fails while err is set.
type fakeNotifier struct {
	mu        sync.Mutex
	err       error
	deals     []string
	failures  [][]string
	recovered [][]string
}

func (f *fakeNotifier) NotifyDeal(_ context.Context, p product.Product, a product.Alert) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	kind := "price drop"
	if a.BackInStock {
		kind = "back in stock"
	}
	f.deals = append(f.deals, p.Name+": "+kind+" at "+p.State.Price.String())
	return nil
}

func (f *fakeNotifier) NotifyFailures(_ context.Context, ps []product.Product) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.failures = append(f.failures, names(ps))
	return nil
}

func (f *fakeNotifier) NotifyRecovered(_ context.Context, ps []product.Product) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.recovered = append(f.recovered, names(ps))
	return nil
}

func names(ps []product.Product) []string {
	var n []string
	for _, p := range ps {
		n = append(n, p.Name)
	}
	slices.Sort(n)
	return n
}

type fixture struct {
	t        *testing.T
	checker  *Checker
	store    *store.Store
	reader   *fakeReader
	notifier *fakeNotifier
	now      time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "pricehawk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &fixture{t: t, store: db, reader: &fakeReader{}, notifier: &fakeNotifier{}, now: start}
	f.checker = &Checker{
		Store:  db,
		Reader: f.reader,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		now:    func() time.Time { return f.now },
		spread: func(d time.Duration) time.Duration { return d },
	}
	f.checker.Configure(Config{Notifier: f.notifier, Interval: time.Hour})
	return f
}

// add watches the product named name, at rawURL, as read now.
func (f *fixture) add(name, rawURL string, w product.Watch, price int64, a shop.Availability) product.Product {
	f.t.Helper()
	f.reader.offer(rawURL, name, price, a)
	it := shop.Item{ID: name, Name: name, URL: rawURL, Offers: []shop.Offer{{Price: eur(price), Availability: a}}}
	p := product.New(it, w, 0, f.now)
	p.State.NextCheck = f.now.Add(time.Hour)
	p, err := f.store.AddProduct(f.t.Context(), p)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

// round checks the products due at the time given, as Run would.
func (f *fixture) round(at time.Time) {
	f.t.Helper()
	f.now = at
	cfg, _ := f.checker.configuration()
	due, _, err := f.checker.due(f.t.Context(), cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	f.checker.round(f.t.Context(), cfg, due)
}

func (f *fixture) product(id int64) product.Product {
	f.t.Helper()
	p, ok, err := f.store.Product(f.t.Context(), id)
	if err != nil || !ok {
		f.t.Fatalf("Product(%d) = %v, %v", id, ok, err)
	}
	return p
}

func TestDeals(t *testing.T) {
	f := newFixture(t)
	const url = "https://www.amazon.es/dp/B0HJ8K5MDK"
	zelda := f.add("Zelda", url, product.Watch{Stock: true, Price: true}, 7499, shop.OutOfStock)

	// Not due yet.
	f.round(start.Add(30 * time.Minute))
	if len(f.reader.reads) != 0 {
		t.Fatalf("read %v before the product was due", f.reader.reads)
	}

	f.reader.offer(url, "Zelda", 7235, shop.InStock)
	f.round(start.Add(time.Hour))
	if want := []string{"Zelda: back in stock at €72.35"}; !slices.Equal(f.notifier.deals, want) {
		t.Errorf("deals = %q, want %q", f.notifier.deals, want)
	}
	p := f.product(zelda.ID)
	if !p.State.NextCheck.Equal(start.Add(2*time.Hour)) || p.State.Price != eur(7235) || !p.State.Told.Buyable {
		t.Errorf("state = %+v, want in stock at €72.35, checked again in an hour", p.State)
	}

	// Telling fails: it is told after the next check instead.
	f.notifier.err = errors.New("telegram is down")
	f.reader.offer(url, "Zelda", 6999, shop.InStock)
	f.round(start.Add(2 * time.Hour))
	f.notifier.err = nil
	f.round(start.Add(3 * time.Hour))
	want := []string{"Zelda: back in stock at €72.35", "Zelda: price drop at €69.99"}
	if !slices.Equal(f.notifier.deals, want) {
		t.Errorf("deals = %q, want %q", f.notifier.deals, want)
	}
	f.round(start.Add(4 * time.Hour))
	if len(f.notifier.deals) != 2 {
		t.Errorf("deals = %q: told again", f.notifier.deals)
	}

	histories, err := f.store.Histories(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var prices []string
	for _, o := range histories[zelda.ID] {
		prices = append(prices, o.Price.String()+" "+string(o.Availability))
	}
	if want := []string{"€74.99 out_of_stock", "€72.35 in_stock", "€69.99 in_stock"}; !slices.Equal(prices, want) {
		t.Errorf("history = %q, want only the changes, %q", prices, want)
	}
}

// A shop that fails every product makes for one message when they fail, and
// one when they are back.
func TestShopFailures(t *testing.T) {
	f := newFixture(t)
	const (
		urlA = "https://mauser.pt/a"
		urlB = "https://mauser.pt/b"
		urlC = "https://eu.store.ui.com/c"
	)
	a := f.add("A", urlA, product.Watch{Stock: true}, 100, shop.InStock)
	f.now = start.Add(20 * time.Minute)
	b := f.add("B", urlB, product.Watch{Stock: true}, 200, shop.InStock)
	c := f.add("C", urlC, product.Watch{Stock: true}, 300, shop.InStock)
	for _, u := range []string{urlA, urlB} {
		f.reader.fail(u, shop.ErrBlocked)
	}

	// A fails first, and has B checked along with its retries.
	at := start.Add(time.Hour)
	f.round(at)
	if got := f.product(b.ID).State.NextCheck; !got.Equal(at.Add(15 * time.Minute)) {
		t.Errorf("B is next checked at %v, want with A's retry, %v", got, at.Add(15*time.Minute))
	}
	if got := f.product(c.ID).State.NextCheck; !got.Equal(start.Add(80 * time.Minute)) {
		t.Errorf("C, of another shop, is next checked at %v, want as before", got)
	}

	for range 4 {
		next := f.product(a.ID).State.NextCheck
		if nb := f.product(b.ID).State.NextCheck; nb.Before(next) {
			next = nb
		}
		f.round(next)
	}
	if want := [][]string{{"A", "B"}}; !equal(f.notifier.failures, want) {
		t.Errorf("failures told = %v, want %v", f.notifier.failures, want)
	}
	if pa, pb := f.product(a.ID), f.product(b.ID); !pa.State.FailureAlerted || !pb.State.FailureAlerted || pa.State.Problem != product.Blocked {
		t.Errorf("A and B = %+v, %+v; want both told, blocked", pa.State, pb.State)
	}

	// Back: A brings B along.
	f.reader.offer(urlA, "A", 100, shop.InStock)
	f.reader.offer(urlB, "B", 200, shop.InStock)
	f.round(f.product(a.ID).State.NextCheck)
	if want := [][]string{{"A", "B"}}; !equal(f.notifier.recovered, want) {
		t.Errorf("recoveries told = %v, want %v", f.notifier.recovered, want)
	}
	if pb := f.product(b.ID); pb.State.Failures != 0 || pb.State.FailureAlerted {
		t.Errorf("B = %+v, want recovered", pb.State)
	}
	if len(f.notifier.deals) != 0 {
		t.Errorf("deals = %v, want none: nothing changed", f.notifier.deals)
	}
}

func TestVariantGone(t *testing.T) {
	f := newFixture(t)
	const url = "https://www.amazon.es/dp/B0HJBHVVM2"
	p := f.add("B0HJBHVVM2", url, product.Watch{Stock: true}, 233700, shop.InStock)
	// The page shows another variant.
	f.reader.offer(url, "B0HJ9QM8HQ", 159493, shop.InStock)

	f.round(start.Add(time.Hour))
	got := f.product(p.ID).State
	if got.Problem != product.VariantGone || got.Price != eur(233700) || len(f.notifier.deals) != 0 {
		t.Errorf("state = %+v, deals = %v; want the variant gone, and the price of another not taken", got, f.notifier.deals)
	}
}

func TestRunAndCheck(t *testing.T) {
	f := newFixture(t)
	const url = "https://www.amazon.es/dp/B0HJ8K5MDK"
	p := f.add("Zelda", url, product.Watch{Stock: true}, 7499, shop.OutOfStock)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- f.checker.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Run = %v, want context.Canceled", err)
		}
	}()

	// Run is idle until the product is due, in an hour.
	waitFor(t, func() bool { return !f.checker.Status().Next.IsZero() })
	if next := f.checker.Status().Next; !next.Equal(start.Add(time.Hour)) {
		t.Errorf("next check = %v, want %v", next, start.Add(time.Hour))
	}

	f.reader.offer(url, "Zelda", 7235, shop.InStock)
	got, err := f.checker.Check(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State.Availability != shop.InStock {
		t.Errorf("checked product = %+v, want in stock", got.State)
	}
	f.notifier.mu.Lock()
	deals := slices.Clone(f.notifier.deals)
	f.notifier.mu.Unlock()
	if want := []string{"Zelda: back in stock at €72.35"}; !slices.Equal(deals, want) {
		t.Errorf("deals = %q, want %q", deals, want)
	}

	if _, err := f.checker.Check(t.Context(), 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("Check of an unknown product = %v, want ErrNotFound", err)
	}

	// A product added due now is checked once Run is woken.
	f.add("Shelly", "https://mauser.pt/x", product.Watch{Stock: true}, 5183, shop.InStock)
	if err := f.store.SetNextChecks(t.Context(), map[int64]time.Time{2: start}); err != nil {
		t.Fatal(err)
	}
	f.checker.Wake()
	waitFor(t, func() bool {
		f.reader.mu.Lock()
		defer f.reader.mu.Unlock()
		return slices.Contains(f.reader.reads, "https://mauser.pt/x")
	})
}

func TestCheckNotConfigured(t *testing.T) {
	c := &Checker{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if _, err := c.Check(t.Context(), 1); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Check before Run = %v, want ErrNotRunning", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, func() bool {
		_, err := c.Check(t.Context(), 1)
		return errors.Is(err, ErrNotConfigured)
	})
	if c.Status().Configured {
		t.Error("Status says configured")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func equal(a, b [][]string) bool {
	return slices.EqualFunc(a, b, func(x, y []string) bool { return slices.Equal(x, y) })
}
