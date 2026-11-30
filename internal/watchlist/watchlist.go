// Package watchlist adds, changes and removes the products watched, as
// asked on the web page, and previews product pages before one is added.
package watchlist

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/shop"
)

// previewTTL is how long a preview is reused: adding the product previewed,
// or one of its variants, then reads no page again.
const previewTTL = 10 * time.Minute

// Store keeps the products.
type Store interface {
	AddProduct(ctx context.Context, p product.Product) (product.Product, error)
	Product(ctx context.Context, id int64) (product.Product, bool, error)
	Products(ctx context.Context) ([]product.Product, error)
	Histories(ctx context.Context) (map[int64][]product.Observation, error)
	SaveWatch(ctx context.Context, p product.Product) (bool, error)
	DeleteProduct(ctx context.Context, id int64) (bool, error)
}

// Reader reads product pages.
type Reader interface {
	Read(ctx context.Context, rawURL string) (shop.Page, error)
}

// Scheduler checks the products.
type Scheduler interface {
	// NextCheck returns when p is due next, after its last check.
	NextCheck(p product.Product) time.Time
	// Wake has the scheduler look at the products again.
	Wake()
}

// ErrNotFound is returned for a product that doesn't exist.
var ErrNotFound = errors.New("no such product")

// Watchlist is the list of products watched.
type Watchlist struct {
	store     Store
	reader    Reader
	scheduler Scheduler
	now       func() time.Time

	mu       sync.Mutex
	previews map[string]preview
}

type preview struct {
	page shop.Page
	at   time.Time
}

// New returns the Watchlist of the products of s, whose pages r reads,
// checked by sch.
func New(s Store, r Reader, sch Scheduler) *Watchlist {
	return &Watchlist{store: s, reader: r, scheduler: sch, now: time.Now, previews: map[string]preview{}}
}

// Listed is a product with the history of its price and availability.
type Listed struct {
	product.Product
	History []product.Observation
}

// List returns every product, in the order they were added, with its
// history.
func (w *Watchlist) List(ctx context.Context) ([]Listed, error) {
	products, err := w.store.Products(ctx)
	if err != nil {
		return nil, err
	}
	histories, err := w.store.Histories(ctx)
	if err != nil {
		return nil, err
	}
	listed := make([]Listed, len(products))
	for i, p := range products {
		listed[i] = Listed{Product: p, History: histories[p.ID]}
	}
	return listed, nil
}

// Preview reads the product page at rawURL, or returns what it read there
// lately.
func (w *Watchlist) Preview(ctx context.Context, rawURL string) (shop.Page, error) {
	now := w.now()
	w.mu.Lock()
	for u, p := range w.previews {
		if now.Sub(p.at) > previewTTL {
			delete(w.previews, u)
		}
	}
	p, ok := w.previews[rawURL]
	w.mu.Unlock()
	if ok {
		return p.page, nil
	}

	page, err := w.reader.Read(ctx, rawURL)
	if err != nil {
		return shop.Page{}, err
	}
	w.mu.Lock()
	w.previews[rawURL] = preview{page: page, at: now}
	for _, it := range page.Items {
		// A variant shown is as good as previewed by its own address.
		if !it.Partial && it.URL != rawURL {
			w.previews[it.URL] = preview{page: page, at: now}
		}
	}
	w.mu.Unlock()
	return page, nil
}

// Add watches the variant identified by itemID of the product at rawURL with
// watch, checking it every interval, or as often as the settings say when 0.
// It returns shop.ErrVariant when the page has no such variant, and the
// store's error for a product watched already.
func (w *Watchlist) Add(ctx context.Context, rawURL, itemID string, watch product.Watch, interval time.Duration) (product.Product, error) {
	page, err := w.Preview(ctx, rawURL)
	if err != nil {
		return product.Product{}, err
	}
	item, err := page.Item(itemID)
	if errors.Is(err, shop.ErrVariant) {
		// A variant the page only names: its own page shows its offers.
		for _, it := range page.Items {
			if it.ID == itemID && it.Partial {
				if page, err = w.Preview(ctx, it.URL); err != nil {
					return product.Product{}, err
				}
				item, err = page.Item(itemID)
				break
			}
		}
	}
	if err != nil {
		return product.Product{}, err
	}

	p := product.New(item, watch, interval, w.now())
	p.State.NextCheck = w.scheduler.NextCheck(p)
	p, err = w.store.AddProduct(ctx, p)
	if err != nil {
		return product.Product{}, err
	}
	w.scheduler.Wake()
	return p, nil
}

// Change is what can change of a product.
type Change struct {
	Watch    product.Watch
	Interval time.Duration
	Paused   bool
}

// Update changes the product with the given ID as ch says. A new interval,
// or resuming the product, reschedules its next check.
func (w *Watchlist) Update(ctx context.Context, id int64, ch Change) (product.Product, error) {
	p, ok, err := w.store.Product(ctx, id)
	if err != nil {
		return product.Product{}, err
	}
	if !ok {
		return product.Product{}, ErrNotFound
	}
	reschedule := ch.Interval != p.Interval || (p.Paused && !ch.Paused)
	p.Watch, p.Interval, p.Paused = ch.Watch, ch.Interval, ch.Paused
	if reschedule && p.State.Failures == 0 {
		p.State.NextCheck = w.scheduler.NextCheck(p)
	}
	if ok, err := w.store.SaveWatch(ctx, p); err != nil {
		return product.Product{}, err
	} else if !ok {
		return product.Product{}, ErrNotFound
	}
	if reschedule {
		w.scheduler.Wake()
	}
	return p, nil
}

// Delete stops watching the product with the given ID, and forgets its
// history.
func (w *Watchlist) Delete(ctx context.Context, id int64) error {
	ok, err := w.store.DeleteProduct(ctx, id)
	if err != nil {
		return fmt.Errorf("deleting product %d: %w", id, err)
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}
