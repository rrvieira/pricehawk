package watchlist

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/shop"
	"github.com/rrvieira/pricehawk/internal/store"
)

var now = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

const (
	parentURL = "https://www.amazon.es/dp/B0HJCT76CB"
	blackURL  = "https://www.amazon.es/dp/B0HJBHVVM2"
)

type fakeReader struct {
	pages map[string]shop.Page
	reads []string
}

func (f *fakeReader) Read(_ context.Context, rawURL string) (shop.Page, error) {
	f.reads = append(f.reads, rawURL)
	if p, ok := f.pages[rawURL]; ok {
		return p, nil
	}
	return shop.Page{}, shop.ErrGone
}

type fakeScheduler struct {
	wakes int
}

func (f *fakeScheduler) NextCheck(p product.Product) time.Time {
	return p.State.CheckedAt.Add(cmp.Or(p.Interval, time.Hour))
}

func (f *fakeScheduler) Wake() { f.wakes++ }

func newTestWatchlist(t *testing.T) (*Watchlist, *fakeReader, *fakeScheduler) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "pricehawk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	blue := shop.Item{ID: "B0HJ9QM8HQ", Name: "iPhone 256 GB azul", URL: "https://www.amazon.es/dp/B0HJ9QM8HQ",
		Offers: []shop.Offer{{Price: shop.Money{Cents: 159493, Currency: "EUR"}, Availability: shop.InStock}}}
	black := shop.Item{ID: "B0HJBHVVM2", Name: "iPhone 1 TB preto", URL: blackURL,
		Offers: []shop.Offer{{Price: shop.Money{Cents: 233700, Currency: "EUR"}, Availability: shop.InStock}}}
	r := &fakeReader{pages: map[string]shop.Page{
		// The product's page shows a default variant, and names the other.
		parentURL: {Selected: -1, Items: []shop.Item{blue, {ID: black.ID, URL: black.URL, Partial: true}}},
		blackURL:  {Selected: 0, Items: []shop.Item{black, {ID: blue.ID, URL: blue.URL, Partial: true}}},
	}}
	s := &fakeScheduler{}
	w := New(db, r, s)
	w.now = func() time.Time { return now }
	return w, r, s
}

func TestAddVariantNamedOnly(t *testing.T) {
	w, r, s := newTestWatchlist(t)
	ctx := t.Context()

	if _, err := w.Preview(ctx, parentURL); err != nil {
		t.Fatal(err)
	}
	watch := product.Watch{Stock: true, Price: true, Target: 220000}
	p, err := w.Add(ctx, parentURL, "B0HJBHVVM2", watch, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == 0 || p.URL != blackURL || p.Name != "iPhone 1 TB preto" || p.State.Price.Cents != 233700 {
		t.Errorf("added %+v, want the black one, read on its own page", p)
	}
	if !p.State.NextCheck.Equal(now.Add(time.Hour)) || s.wakes != 1 {
		t.Errorf("next check %v, %d wakes; want in an hour, and the scheduler woken", p.State.NextCheck, s.wakes)
	}
	if want := []string{parentURL, blackURL}; !slices.Equal(r.reads, want) {
		t.Errorf("read %v, want %v: the preview is reused", r.reads, want)
	}

	if _, err := w.Add(ctx, blackURL, "B0HJBHVVM2", watch, 0); !errors.Is(err, store.ErrDuplicate) {
		t.Errorf("adding it again = %v, want ErrDuplicate", err)
	}
	if _, err := w.Add(ctx, blackURL, "B0NOTTHERE", watch, 0); !errors.Is(err, shop.ErrVariant) {
		t.Errorf("adding a variant not on the page = %v, want ErrVariant", err)
	}
	if len(r.reads) != 2 {
		t.Errorf("read %v: the page of the variant shown was read again", r.reads)
	}
}

func TestPreviewExpires(t *testing.T) {
	w, r, _ := newTestWatchlist(t)
	for _, at := range []time.Time{now, now.Add(5 * time.Minute), now.Add(11 * time.Minute)} {
		w.now = func() time.Time { return at }
		if _, err := w.Preview(t.Context(), blackURL); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.reads) != 2 {
		t.Errorf("read %d times, want 2: once, then again once expired", len(r.reads))
	}
	if _, err := w.Preview(t.Context(), "https://www.amazon.es/dp/GONE"); !errors.Is(err, shop.ErrGone) {
		t.Errorf("Preview of a missing page = %v", err)
	}
}

func TestUpdateAndDelete(t *testing.T) {
	w, _, s := newTestWatchlist(t)
	ctx := t.Context()
	p, err := w.Add(ctx, blackURL, "B0HJBHVVM2", product.Watch{Stock: true}, 0)
	if err != nil {
		t.Fatal(err)
	}

	ch := Change{Watch: product.Watch{Price: true, Target: 200000}, Interval: 30 * time.Minute}
	got, err := w.Update(ctx, p.ID, ch)
	if err != nil {
		t.Fatal(err)
	}
	if got.Watch != ch.Watch || got.Interval != ch.Interval || !got.State.NextCheck.Equal(now.Add(30*time.Minute)) {
		t.Errorf("updated %+v, want the change and the next check in 30 minutes", got)
	}
	if s.wakes != 2 {
		t.Errorf("%d wakes, want 2: on add and on reschedule", s.wakes)
	}

	listed, err := w.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Watch != ch.Watch || len(listed[0].History) != 1 {
		t.Errorf("List = %+v, want the product changed, with its first observation", listed)
	}

	if _, err := w.Update(ctx, 99, ch); !errors.Is(err, ErrNotFound) {
		t.Errorf("Update of an unknown product = %v, want ErrNotFound", err)
	}
	if err := w.Delete(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.Delete(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting again = %v, want ErrNotFound", err)
	}
}
