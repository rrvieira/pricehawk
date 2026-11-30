// Package product holds what pricehawk watches: the products, what to be
// told about each, and how each check changes what is known of them and
// what is worth telling.
package product

import (
	"errors"
	"time"

	"github.com/rrvieira/pricehawk/internal/shop"
)

// Watch tells what to be told about a product.
type Watch struct {
	// Stock tells when it can be bought again.
	Stock bool `json:"stock"`
	// Price tells when its price drops: to Target or below, or by any
	// amount when Target is 0.
	Price bool `json:"price"`
	// Target is a price in cents.
	Target int64 `json:"target"`
	// OtherSellers counts the offers of the sellers the shop vouches for,
	// besides its own: Amazon's other stores, on Amazon.
	OtherSellers bool `json:"otherSellers"`
}

// Product is a variant of a product being watched.
type Product struct {
	ID int64
	// URL leads to the exact variant watched, identified by ItemID: see
	// shop.Item.
	URL        string
	ItemID     string
	Name       string
	ImageURL   string
	Attributes []shop.Attribute
	Watch      Watch
	// Interval is how often to check the product, or 0 for the default of
	// the settings.
	Interval time.Duration
	Paused   bool
	State    State

	CreatedAt time.Time
}

// Shop names the shop of p, e.g. amazon.es.
func (p Product) Shop() string {
	return shop.Shop(p.URL)
}

// State is what the checks of a product found.
type State struct {
	// ReadAt is when the product was last read, and the rest what was read
	// then: the offer that counts, if any. Availability is "" before the
	// first reading.
	ReadAt       time.Time
	Price        shop.Money
	Availability shop.Availability
	Seller       string

	// CheckedAt is when the product was last checked, successfully or not,
	// and NextCheck when it is next.
	CheckedAt time.Time
	NextCheck time.Time

	// Failures counts the checks in a row that failed, since FailingSince.
	// Problem and Error tell why the last one did.
	Failures     int
	FailingSince time.Time
	Problem      Problem
	Error        string
	// FailureAlerted is true while the failures have been told.
	FailureAlerted bool

	// Told is what was last told, or seen without being worth telling: what
	// the next reading is compared to.
	Told Told
}

// Told is what the user knows of a product.
type Told struct {
	Buyable bool
	// Price is the one the next is compared to: the last one seen, or under
	// the target the lowest one told since it went under.
	Price shop.Money
}

// Reading is what a check read of a product: its offer that counts.
type Reading struct {
	Price        shop.Money
	Availability shop.Availability
	Seller       string
}

// Read returns the reading of it, watched with w: its best offer that
// counts, or out of stock without one.
func Read(it shop.Item, w Watch) Reading {
	for _, o := range it.Offers {
		if o.Seller == "" || w.OtherSellers {
			return Reading{Price: o.Price, Availability: o.Availability, Seller: o.Seller}
		}
	}
	return Reading{Availability: shop.OutOfStock}
}

// New returns the product of it, read at now, to be watched with w and
// checked every interval, or as often as the settings say when 0. What was
// read is what the user knows: nothing is worth telling until it changes.
func New(it shop.Item, w Watch, interval time.Duration, now time.Time) Product {
	r := Read(it, w)
	return Product{
		URL:        it.URL,
		ItemID:     it.ID,
		Name:       it.Name,
		ImageURL:   it.ImageURL,
		Attributes: it.Attributes,
		Watch:      w,
		Interval:   interval,
		State: State{
			ReadAt:       now,
			Price:        r.Price,
			Availability: r.Availability,
			Seller:       r.Seller,
			CheckedAt:    now,
			Told:         told(Told{}, r, w),
		},
		CreatedAt: now,
	}
}

// Alert is what a check found worth telling about a product.
type Alert struct {
	// BackInStock means it can be bought again.
	BackInStock bool
	// PriceDrop means its price dropped as watched, from Was when known.
	PriceDrop bool
	Was       shop.Money
	// Recovered means it could be checked again, after failures that were
	// told.
	Recovered bool
}

// Deal reports whether a tells of a better chance to buy.
func (a Alert) Deal() bool {
	return a.BackInStock || a.PriceDrop
}

// Succeed returns the state after a check at now read r of a product
// watched with w, and what is worth telling. The state returned takes it as
// told: if telling it fails, its Told and FailureAlerted must be those of s
// again, so that it is told after the next check.
func (s State) Succeed(r Reading, w Watch, now time.Time) (State, Alert) {
	var a Alert
	buyable := r.Availability.Buyable()
	if w.Stock && buyable && !s.Told.Buyable {
		a.BackInStock = true
	}
	if w.Price && buyable && r.Price.Known() {
		base := s.Told.Price
		comparable := base.Known() && base.Currency == r.Price.Currency
		if w.Target > 0 {
			a.PriceDrop = r.Price.Cents <= w.Target && (!comparable || base.Cents > w.Target || r.Price.Cents < base.Cents)
		} else {
			a.PriceDrop = comparable && r.Price.Cents < base.Cents
		}
		if a.PriceDrop && comparable && base.Cents != r.Price.Cents {
			a.Was = base
		}
	}
	a.Recovered = s.FailureAlerted

	s.ReadAt, s.CheckedAt = now, now
	s.Price, s.Availability, s.Seller = r.Price, r.Availability, r.Seller
	s.Failures, s.FailingSince, s.Problem, s.Error = 0, time.Time{}, "", ""
	s.FailureAlerted = false
	s.Told = told(s.Told, r, w)
	return s, a
}

// told returns what the user knows of a product once told about reading r,
// having known prev, when watched with w.
func told(prev Told, r Reading, w Watch) Told {
	t := Told{Buyable: r.Availability.Buyable(), Price: prev.Price}
	if !t.Buyable || !r.Price.Known() {
		// Its price, when it can be bought again, is compared to the last
		// one it could be bought at.
		return t
	}
	t.Price = r.Price
	if w.Target > 0 && r.Price.Cents <= w.Target && prev.Price.Known() &&
		prev.Price.Currency == r.Price.Currency && prev.Price.Cents <= w.Target {
		// Under the target, only a price lower than the lowest told is
		// worth telling.
		t.Price.Cents = min(prev.Price.Cents, r.Price.Cents)
	}
	return t
}

// The bounds of how often a product is checked: often enough to matter,
// and seldom enough for shops not to take pricehawk for a bot.
const (
	MinInterval = 15 * time.Minute
	MaxInterval = 7 * 24 * time.Hour
)

// AlertAfter is how many checks in a row must fail for the failures to be
// told: a single failure is often a passing one.
const AlertAfter = 3

// retryDelays are how soon to check again after the first failures in a
// row, at most the interval. Afterwards, the interval applies.
var retryDelays = []time.Duration{15 * time.Minute, 30 * time.Minute}

// Fail returns the state after a check at now failed with err.
func (s State) Fail(err error, now time.Time) State {
	s.CheckedAt = now
	if s.Failures == 0 {
		s.FailingSince = now
	}
	s.Failures++
	s.Problem = ProblemOf(err)
	s.Error = err.Error()
	return s
}

// FailureDue reports whether the failures of s are to be told now.
func (s State) FailureDue() bool {
	return s.Failures >= AlertAfter && !s.FailureAlerted
}

// RetryDelay returns how soon to check again a product checked every
// interval, after s.Failures failures in a row.
func (s State) RetryDelay(interval time.Duration) time.Duration {
	if s.Failures >= 1 && s.Failures <= len(retryDelays) {
		return min(retryDelays[s.Failures-1], interval)
	}
	return interval
}

// Problem tells why a product could not be checked.
type Problem string

// The problems. They are stored: they must not change.
const (
	// Blocked means the shop took pricehawk for a bot.
	Blocked Problem = "blocked"
	// Unreadable means the page has no price or availability that can be
	// read: the shop changed it.
	Unreadable Problem = "unreadable"
	// VariantGone means the page doesn't show the variant watched anymore.
	VariantGone Problem = "variant"
	// PageGone means the page doesn't exist anymore.
	PageGone Problem = "gone"
	// Unreachable means the shop could not be reached, or failed.
	Unreachable Problem = "unreachable"
)

// ProblemOf returns the problem err tells of.
func ProblemOf(err error) Problem {
	switch {
	case errors.Is(err, shop.ErrBlocked):
		return Blocked
	case errors.Is(err, shop.ErrNoProduct):
		return Unreadable
	case errors.Is(err, shop.ErrVariant):
		return VariantGone
	case errors.Is(err, shop.ErrGone):
		return PageGone
	default:
		return Unreachable
	}
}

// ShopWide reports whether p likely affects every product of the shop, as
// when the shop changed its pages or blocks pricehawk.
func (p Problem) ShopWide() bool {
	return p == Blocked || p == Unreadable
}

// Observation is a price and availability a product had from a time on.
type Observation struct {
	At           time.Time
	Price        shop.Money
	Availability shop.Availability
}

// Changed reports whether r differs from what s read last, or s read
// nothing yet: an observation to record.
func (s State) Changed(r Reading) bool {
	return s.Availability == "" || r.Availability != s.Availability || r.Price != s.Price
}
