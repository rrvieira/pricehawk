// Package shop reads what product pages tell: which variants a product has,
// and the price and availability of each. Amazon has a reader of its own;
// other shops are read from the schema.org data they publish for search
// engines (JSON-LD).
package shop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

var (
	// ErrBlocked means the shop answered with a challenge or a captcha,
	// as it does to the clients it takes for bots.
	ErrBlocked = errors.New("blocked by the shop's bot protection")
	// ErrGone means the page doesn't exist (anymore).
	ErrGone = errors.New("the page no longer exists")
	// ErrNoProduct means the page shows no price or availability that can
	// be read: it is no product page, or the shop changed it.
	ErrNoProduct = errors.New("no price or availability found on the page")
	// ErrVariant means the page doesn't show the variant asked for.
	ErrVariant = errors.New("the page doesn't show the chosen variant")
)

// Availability tells whether an offer can be bought.
type Availability string

// The availabilities. They are stored: they must not change.
const (
	InStock Availability = "in_stock"
	// PreOrder can be ordered now and ships later: a pre-order or a back
	// order.
	PreOrder   Availability = "pre_order"
	OutOfStock Availability = "out_of_stock"
)

// Buyable reports whether an offer with availability a can be ordered.
func (a Availability) Buyable() bool {
	return a == InStock || a == PreOrder
}

// Attribute is a trait that sets a variant apart, e.g. Colour: Black.
type Attribute struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Offer is a way to buy an item.
type Offer struct {
	// Price is unknown when the page shows none.
	Price        Money
	Availability Availability
	// Seller is who sells the item when that is not the shop itself, and
	// it is a seller the shop's reader trusts: another Amazon store selling
	// on amazon.es, e.g. "Amazon UK". Other sellers are left out.
	Seller string
}

// Item is an exact variant of a product: a colour and a size, say.
type Item struct {
	// ID identifies the variant within its shop: Amazon's ASIN, or the SKU
	// of the schema.org data. It is empty for a product without variants
	// that has none.
	ID   string
	Name string
	// URL leads to the variant, without the tracking parameters of the
	// link it was found through.
	URL        string
	ImageURL   string
	Attributes []Attribute
	// Offers are the ways to buy the item that count, best first: the
	// buyable ones first, cheapest first. Empty when nobody sells it.
	Offers []Offer
	// Partial is true when the page names the variant but doesn't show its
	// offers: its URL shows them.
	Partial bool
}

// Page is what a product page tells.
type Page struct {
	// Items are the variants of the product, which has at least one.
	Items []Item
	// Selected is the index in Items of the variant the link chose, or -1
	// when the page leaves the choice to the visitor.
	Selected int
}

// Item returns the variant identified by id, when the page shows its
// offers. It returns ErrVariant otherwise.
func (p Page) Item(id string) (Item, error) {
	for _, it := range p.Items {
		if it.ID == id && !it.Partial {
			return it, nil
		}
	}
	return Item{}, ErrVariant
}

// Reader reads product pages, with the reader made for their shop.
type Reader struct {
	fetcher *Fetcher
}

// NewReader returns a Reader that gets pages with f.
func NewReader(f *Fetcher) *Reader {
	return &Reader{fetcher: f}
}

// Read reads the product page at rawURL.
func (r *Reader) Read(ctx context.Context, rawURL string) (Page, error) {
	u, err := ParseURL(rawURL)
	if err != nil {
		return Page{}, err
	}
	if store, ok := amazonStore(u.Host); ok {
		return r.readAmazon(ctx, store, u)
	}
	return r.readStructured(ctx, u)
}

// ParseURL parses the address of a product page, which must be a web
// address.
func ParseURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q is not a web address", rawURL)
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	return u, nil
}

// Shop names the shop of a product page, for people: its host without the
// www, e.g. amazon.es.
func Shop(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// sortOffers puts the buyable offers first, cheapest first.
func sortOffers(offers []Offer) {
	slices.SortStableFunc(offers, func(a, b Offer) int {
		if a.Availability.Buyable() != b.Availability.Buyable() {
			if a.Availability.Buyable() {
				return -1
			}
			return 1
		}
		if a.Price.Known() != b.Price.Known() {
			if a.Price.Known() {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Price.Cents, b.Price.Cents)
	})
}
