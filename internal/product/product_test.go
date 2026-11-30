package product

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/rrvieira/pricehawk/internal/shop"
)

var now = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

func eur(cents int64) shop.Money {
	return shop.Money{Cents: cents, Currency: "EUR"}
}

func inStock(cents int64) Reading {
	return Reading{Price: eur(cents), Availability: shop.InStock}
}

var soldOut = Reading{Availability: shop.OutOfStock}

func TestRead(t *testing.T) {
	item := shop.Item{Offers: []shop.Offer{
		{Price: eur(7235), Availability: shop.InStock, Seller: "Amazon UK"},
		{Price: eur(7499), Availability: shop.InStock},
	}}
	if got, want := Read(item, Watch{}), inStock(7499); got != want {
		t.Errorf("Read = %+v, want the shop's own offer, %+v", got, want)
	}
	want := Reading{Price: eur(7235), Availability: shop.InStock, Seller: "Amazon UK"}
	if got := Read(item, Watch{OtherSellers: true}); got != want {
		t.Errorf("Read with other sellers = %+v, want the best offer, %+v", got, want)
	}
	if got := Read(shop.Item{Offers: item.Offers[:1]}, Watch{}); got != soldOut {
		t.Errorf("Read without an offer that counts = %+v, want out of stock", got)
	}
}

// TestAlerts follows a product through readings, each with what is worth
// telling after it.
func TestAlerts(t *testing.T) {
	type step struct {
		read Reading
		want Alert
	}
	for _, tc := range []struct {
		name  string
		watch Watch
		first Reading
		steps []step
	}{
		{
			name:  "back in stock",
			watch: Watch{Stock: true},
			first: soldOut,
			steps: []step{
				{soldOut, Alert{}},
				{inStock(7499), Alert{BackInStock: true}},
				{inStock(7000), Alert{}},
				{soldOut, Alert{}},
				{Reading{Availability: shop.PreOrder}, Alert{BackInStock: true}},
			},
		},
		{
			name:  "any drop",
			watch: Watch{Price: true},
			first: inStock(10000),
			steps: []step{
				{inStock(10000), Alert{}},
				{inStock(9500), Alert{PriceDrop: true, Was: eur(10000)}},
				{inStock(9800), Alert{}},
				{inStock(9700), Alert{PriceDrop: true, Was: eur(9800)}},
				// Not when it can't be bought, and against the last price it
				// could be bought at when it can again.
				{Reading{Price: eur(5000), Availability: shop.OutOfStock}, Alert{}},
				{inStock(9000), Alert{PriceDrop: true, Was: eur(9700)}},
			},
		},
		{
			name:  "target",
			watch: Watch{Price: true, Target: 9000},
			first: inStock(10000),
			steps: []step{
				{inStock(9100), Alert{}},
				{inStock(8900), Alert{PriceDrop: true, Was: eur(9100)}},
				// Under the target, only lower than the lowest told.
				{inStock(8950), Alert{}},
				{inStock(8900), Alert{}},
				{inStock(8500), Alert{PriceDrop: true, Was: eur(8900)}},
				{inStock(9500), Alert{}},
				{inStock(9000), Alert{PriceDrop: true, Was: eur(9500)}},
			},
		},
		{
			name:  "target, back in stock under it",
			watch: Watch{Stock: true, Price: true, Target: 9000},
			first: soldOut,
			steps: []step{
				{inStock(8000), Alert{BackInStock: true, PriceDrop: true}},
				{inStock(8000), Alert{}},
			},
		},
		{
			name:  "under the target when added",
			watch: Watch{Price: true, Target: 9000},
			first: inStock(8000),
			steps: []step{
				{inStock(8000), Alert{}},
				{inStock(7900), Alert{PriceDrop: true, Was: eur(8000)}},
			},
		},
		{
			name:  "price not watched",
			watch: Watch{Stock: true},
			first: inStock(10000),
			steps: []step{{inStock(1000), Alert{}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(shop.Item{Offers: []shop.Offer{{Price: tc.first.Price, Availability: tc.first.Availability}}}, tc.watch, 0, now)
			s := p.State
			for i, st := range tc.steps {
				var got Alert
				s, got = s.Succeed(st.read, tc.watch, now)
				if got != st.want {
					t.Errorf("step %d, %+v: alert %+v, want %+v", i, st.read, got, st.want)
				}
			}
		})
	}
}

func TestFailures(t *testing.T) {
	const interval = time.Hour
	s := New(shop.Item{Offers: []shop.Offer{{Price: eur(100), Availability: shop.InStock}}}, Watch{Stock: true}, 0, now).State

	var delays []time.Duration
	for i := range AlertAfter {
		at := now.Add(time.Duration(i) * time.Minute)
		s = s.Fail(fmt.Errorf("reading: %w", shop.ErrBlocked), at)
		delays = append(delays, s.RetryDelay(interval))
		if due := s.FailureDue(); due != (i == AlertAfter-1) {
			t.Errorf("after %d failures, FailureDue = %v", i+1, due)
		}
	}
	if want := []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour}; fmt.Sprint(delays) != fmt.Sprint(want) {
		t.Errorf("retry delays = %v, want %v", delays, want)
	}
	if s.Problem != Blocked || !s.FailingSince.Equal(now) || s.Failures != AlertAfter {
		t.Errorf("state = %+v, want blocked since the first failure", s)
	}
	if d := s.RetryDelay(10 * time.Minute); d != 10*time.Minute {
		t.Errorf("retry delay with a 10 minutes interval = %v, want the interval", d)
	}

	s.FailureAlerted = true
	s, a := s.Succeed(inStock(100), Watch{Stock: true}, now)
	if a != (Alert{Recovered: true}) {
		t.Errorf("alert after recovering = %+v, want only Recovered", a)
	}
	if s.Failures != 0 || s.Problem != "" || s.Error != "" || s.FailureAlerted || !s.FailingSince.IsZero() {
		t.Errorf("state after recovering = %+v, want no failure left", s)
	}
}

func TestProblemOf(t *testing.T) {
	for err, want := range map[error]Problem{
		shop.ErrBlocked:                          Blocked,
		fmt.Errorf("x: %w", shop.ErrNoProduct):   Unreadable,
		shop.ErrVariant:                          VariantGone,
		shop.ErrGone:                             PageGone,
		&shop.StatusError{StatusCode: 503}:       Unreachable,
		errors.New("dial tcp: connection reset"): Unreachable,
	} {
		if got := ProblemOf(err); got != want {
			t.Errorf("ProblemOf(%v) = %q, want %q", err, got, want)
		}
	}
}

func TestChanged(t *testing.T) {
	s := State{Price: eur(100), Availability: shop.InStock}
	for r, want := range map[Reading]bool{
		inStock(100): false,
		inStock(99):  true,
		{Price: eur(100), Availability: shop.OutOfStock}: true,
	} {
		if got := s.Changed(r); got != want {
			t.Errorf("Changed(%+v) = %v, want %v", r, got, want)
		}
	}
	if !(State{}).Changed(soldOut) {
		t.Error("the first reading is no change")
	}
}
