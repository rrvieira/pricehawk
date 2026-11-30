// Package checker checks the products watched, each as often as set, and
// tells what it finds worth telling: deals, as soon as found, and failures
// and recoveries, a message for those of a round of checks.
package checker

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/shop"
)

// Store keeps the products and their state.
type Store interface {
	Products(ctx context.Context) ([]product.Product, error)
	// Product reports false when there is no such product.
	Product(ctx context.Context, id int64) (product.Product, bool, error)
	// SaveState reports false when there is no such product.
	SaveState(ctx context.Context, id int64, st product.State, obs *product.Observation) (bool, error)
	SetNextChecks(ctx context.Context, next map[int64]time.Time) error
	SetFailureAlerted(ctx context.Context, ids []int64, alerted bool) error
}

// Reader reads product pages.
type Reader interface {
	Read(ctx context.Context, rawURL string) (shop.Page, error)
}

// Notifier tells what the checks find.
type Notifier interface {
	NotifyDeal(ctx context.Context, p product.Product, a product.Alert) error
	NotifyFailures(ctx context.Context, ps []product.Product) error
	NotifyRecovered(ctx context.Context, ps []product.Product) error
}

// Config is where the alerts go, and how often products are checked unless
// set otherwise for one. It may change while the checker runs.
type Config struct {
	Notifier Notifier
	Interval time.Duration
}

var (
	// ErrNotConfigured is returned by Check before the checker is given a
	// Config.
	ErrNotConfigured = errors.New("checker: not configured")
	// ErrNotRunning is returned by Check when Run is not running.
	ErrNotRunning = errors.New("checker: not running")
	// ErrNotFound is returned by Check for a product that doesn't exist.
	ErrNotFound = errors.New("checker: no such product")
)

// retryAfterError is how soon Run looks at the products again after failing
// to load them.
const retryAfterError = time.Minute

// Checker checks products. Its exported fields must be set before calling
// Run, and not changed afterwards. It only checks once it is given a Config.
type Checker struct {
	Store  Store
	Reader Reader
	Logger *slog.Logger

	// now returns the current time, which is time.Now when nil.
	now func() time.Time
	// spread returns about d, which it is when nil: the checks of products
	// added at the same time drift apart, rather than hitting a shop all at
	// once forever.
	spread func(d time.Duration) time.Duration

	mu     sync.Mutex
	config *Config
	// rescheduled is true when the default interval changed: the products
	// using it are to be rescheduled.
	rescheduled bool
	// wake wakes Run, to look at the products again.
	wake chan struct{}
	// ctx is the context of Run, which every check gets.
	ctx context.Context
	// checking holds the products being checked, each with a channel closed
	// once done.
	checking map[int64]chan struct{}
	// rounds counts the rounds of checks in progress.
	rounds int
	next   time.Time
	// manual tracks the checks asked for, which Run waits for before
	// returning.
	manual sync.WaitGroup
}

// Status tells what the checker is up to.
type Status struct {
	// Configured is false until the checker is given a Config, which it
	// needs to check.
	Configured bool
	// Checking is true while products are being checked.
	Checking bool
	// Next is when the next product is due, if any is.
	Next time.Time
}

// Configure sets where the alerts go and the default interval, from the next
// check on. The first Config starts the checks.
func (c *Checker) Configure(cfg Config) {
	c.mu.Lock()
	if c.config != nil && c.config.Interval != cfg.Interval {
		c.rescheduled = true
	}
	c.config = &cfg
	c.mu.Unlock()
	c.Wake()
}

// Wake makes the checker look at the products again, as when one was added
// or rescheduled.
func (c *Checker) Wake() {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case c.wakeup() <- struct{}{}:
	default:
		// Run is to look already.
	}
}

// wakeup returns the channel that wakes Run. c.mu must be held.
func (c *Checker) wakeup() chan struct{} {
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	return c.wake
}

// Status returns what the checker is up to.
func (c *Checker) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Status{Configured: c.config != nil, Checking: c.rounds > 0, Next: c.next}
}

// NextCheck returns when to check p next, from its last check and interval
// in c's Config: right away when that time is past, as for a product paused
// for long.
func (c *Checker) NextCheck(p product.Product) time.Time {
	cfg, _ := c.configuration()
	interval := cmp.Or(p.Interval, cfg.Interval, time.Hour)
	return p.State.CheckedAt.Add(c.spreadOut(interval))
}

// Run checks the products when due, once configured, until ctx is done. It
// returns ctx.Err().
func (c *Checker) Run(ctx context.Context) error {
	c.mu.Lock()
	c.ctx = ctx
	wake := c.wakeup()
	c.mu.Unlock()
	// The checks asked for use what Run's caller tears down after it.
	defer c.manual.Wait()

	for {
		var timer *time.Timer
		var wait <-chan time.Time
		if cfg, ok := c.configuration(); ok {
			due, next, err := c.due(ctx, cfg)
			switch {
			case err != nil:
				if ctx.Err() == nil {
					c.Logger.Error("loading the products", "error", err)
				}
				next = c.clock().Add(retryAfterError)
			case len(due) > 0:
				if c.round(ctx, cfg, due) {
					continue
				}
				// Checks that could not be saved stay due: not right away.
				next = c.clock().Add(retryAfterError)
			}
			c.mu.Lock()
			c.next = next
			c.mu.Unlock()
			if !next.IsZero() {
				timer = time.NewTimer(next.Sub(c.clock()))
				wait = timer.C
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-wait:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// due returns the products due for a check now, in the order they became
// due, and when the next one is due after them, if any is.
func (c *Checker) due(ctx context.Context, cfg Config) ([]product.Product, time.Time, error) {
	products, err := c.Store.Products(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := c.reschedule(ctx, cfg, products); err != nil {
		return nil, time.Time{}, err
	}

	now := c.clock()
	var due []product.Product
	var next time.Time
	c.mu.Lock()
	for _, p := range products {
		if _, busy := c.checking[p.ID]; p.Paused || busy {
			continue
		}
		if at := p.State.NextCheck; !at.After(now) {
			due = append(due, p)
		} else if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	c.mu.Unlock()
	slices.SortStableFunc(due, func(a, b product.Product) int { return a.State.NextCheck.Compare(b.State.NextCheck) })
	return due, next, nil
}

// reschedule moves the next checks of the products that use the default
// interval when it changed, updating products to match.
func (c *Checker) reschedule(ctx context.Context, cfg Config, products []product.Product) error {
	c.mu.Lock()
	changed := c.rescheduled
	c.rescheduled = false
	c.mu.Unlock()
	if !changed {
		return nil
	}
	next := map[int64]time.Time{}
	for i, p := range products {
		if p.Interval == 0 && p.State.Failures == 0 {
			products[i].State.NextCheck = p.State.CheckedAt.Add(c.spreadOut(cfg.Interval))
			next[p.ID] = products[i].State.NextCheck
		}
	}
	return c.Store.SetNextChecks(ctx, next)
}

// Check checks the product with the given ID now, unless it is being checked
// already, in which case it waits for that check, and returns it as
// checked. ctx bounds only the wait: the check goes on regardless.
func (c *Checker) Check(ctx context.Context, id int64) (product.Product, error) {
	c.mu.Lock()
	runCtx, cfg := c.ctx, c.config
	running := runCtx != nil && runCtx.Err() == nil
	if running {
		c.manual.Add(1)
	}
	c.mu.Unlock()
	switch {
	case !running:
		return product.Product{}, ErrNotRunning
	case cfg == nil:
		c.manual.Done()
		return product.Product{}, ErrNotConfigured
	}

	done := make(chan error, 1)
	go func() {
		defer c.manual.Done()
		if busy := c.busy(id); busy != nil {
			<-busy
			done <- nil
			return
		}
		p, ok, err := c.Store.Product(runCtx, id)
		switch {
		case err != nil:
			done <- err
		case !ok:
			done <- ErrNotFound
		default:
			c.round(runCtx, *cfg, []product.Product{p})
			done <- nil
		}
	}()
	select {
	case err := <-done:
		if err != nil {
			return product.Product{}, err
		}
	case <-ctx.Done():
		return product.Product{}, ctx.Err()
	}
	p, ok, err := c.Store.Product(ctx, id)
	if err == nil && !ok {
		err = ErrNotFound
	}
	return p, err
}

// result is how the check of a product went.
type result struct {
	product product.Product
	alert   product.Alert
	failed  bool
	// saved is false when the check could not be saved.
	saved bool
}

// round checks products, those of each shop one after the other and the
// shops at the same time, then tells their failures and recoveries. It
// reports false when a check could not be saved.
func (c *Checker) round(ctx context.Context, cfg Config, products []product.Product) bool {
	c.mu.Lock()
	c.rounds++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.rounds--
		c.mu.Unlock()
	}()

	byShop := map[string][]product.Product{}
	var shops []string
	for _, p := range products {
		s := p.Shop()
		if _, ok := byShop[s]; !ok {
			shops = append(shops, s)
		}
		byShop[s] = append(byShop[s], p)
	}

	var (
		mu      sync.Mutex
		results []result
		saved   = true
		wg      sync.WaitGroup
	)
	for _, s := range shops {
		wg.Go(func() {
			queue := byShop[s]
			queued := map[int64]bool{}
			for _, p := range queue {
				queued[p.ID] = true
			}
			for i := 0; i < len(queue); i++ {
				r, ok := c.checkProduct(ctx, cfg, queue[i].ID)
				if !ok {
					continue
				}
				mu.Lock()
				results = append(results, r)
				saved = saved && r.saved
				mu.Unlock()
				if r.alert.Recovered {
					// The shop is back: the others that failed with it are
					// checked now, to be told back with it.
					queue = append(queue, c.failing(ctx, s, queued)...)
				}
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return true
	}
	c.tellFailures(ctx, cfg, results)
	c.tellRecoveries(ctx, cfg, results)
	return saved
}

// failing returns the products of shopName that are failing, but for those
// in skip, and adds them to skip.
func (c *Checker) failing(ctx context.Context, shopName string, skip map[int64]bool) []product.Product {
	products, err := c.Store.Products(ctx)
	if err != nil {
		c.Logger.Error("loading the products", "error", err)
		return nil
	}
	var failing []product.Product
	for _, p := range products {
		if p.Shop() == shopName && p.State.Failures > 0 && !p.Paused && !skip[p.ID] {
			skip[p.ID] = true
			failing = append(failing, p)
		}
	}
	return failing
}

// checkProduct checks the product with the given ID, unless it is being
// checked already or was deleted, which it reports with false. It tells
// right away the deal found, if any.
func (c *Checker) checkProduct(ctx context.Context, cfg Config, id int64) (result, bool) {
	release, ok := c.claim(id)
	if !ok {
		return result{}, false
	}
	defer release()

	// As it is now: it may have changed since the round started.
	p, ok, err := c.Store.Product(ctx, id)
	if err != nil || !ok {
		if err != nil && ctx.Err() == nil {
			c.Logger.Error("loading a product", "id", id, "error", err)
		}
		return result{}, false
	}
	interval := cmp.Or(p.Interval, cfg.Interval)
	log := c.Logger.With("id", p.ID, "shop", p.Shop(), "name", p.Name)

	page, err := c.Reader.Read(ctx, p.URL)
	var item shop.Item
	if err == nil {
		item, err = page.Item(p.ItemID)
	}
	if ctx.Err() != nil {
		// Shutting down: the product didn't fail.
		return result{}, false
	}
	now := c.clock()

	if err != nil {
		st := p.State.Fail(err, now)
		st.NextCheck = now.Add(c.spreadOut(st.RetryDelay(interval)))
		log.Warn("check failed", "failures", st.Failures, "problem", st.Problem, "error", err)
		if st.Problem.ShopWide() {
			c.pullForward(ctx, p, st.NextCheck)
		}
		p.State = st
		return result{product: p, failed: true, saved: c.save(ctx, log, p, nil)}, true
	}

	reading := product.Read(item, p.Watch)
	var obs *product.Observation
	if p.State.Changed(reading) {
		obs = &product.Observation{At: now, Price: reading.Price, Availability: reading.Availability}
	}
	prev := p.State
	st, alert := prev.Succeed(reading, p.Watch, now)
	st.NextCheck = now.Add(c.spreadOut(interval))
	p.State = st
	log.Info("checked", "price", reading.Price.String(), "availability", reading.Availability, "seller", reading.Seller,
		"back_in_stock", alert.BackInStock, "price_drop", alert.PriceDrop)

	if alert.Deal() {
		if err := cfg.Notifier.NotifyDeal(ctx, p, alert); err != nil {
			// Told after the next check, then.
			log.Error("telling a deal", "error", err)
			p.State.Told = prev.Told
		}
	}
	return result{product: p, alert: alert, saved: c.save(ctx, log, p, obs)}, true
}

// pullForward has the other products of the shop of p checked at the
// same time as p, at, when that is sooner: when a shop fails them all, they
// fail together, and are told together.
func (c *Checker) pullForward(ctx context.Context, p product.Product, at time.Time) {
	products, err := c.Store.Products(ctx)
	if err != nil {
		c.Logger.Error("loading the products", "error", err)
		return
	}
	next := map[int64]time.Time{}
	for _, o := range products {
		if o.ID != p.ID && o.Shop() == p.Shop() && !o.Paused && o.State.NextCheck.After(at) {
			next[o.ID] = at
		}
	}
	if err := c.Store.SetNextChecks(ctx, next); err != nil {
		c.Logger.Error("rescheduling the products of a shop", "shop", p.Shop(), "error", err)
	}
}

// tellFailures tells the products of results whose failures are due to be
// told, along with every other product of their shops failing and not told
// yet: a shop failing them all makes for a single message.
func (c *Checker) tellFailures(ctx context.Context, cfg Config, results []result) {
	shops := map[string]bool{}
	for _, r := range results {
		if r.failed && r.product.State.FailureDue() {
			shops[r.product.Shop()] = true
		}
	}
	if len(shops) == 0 {
		return
	}
	products, err := c.Store.Products(ctx)
	if err != nil {
		c.Logger.Error("loading the products", "error", err)
		return
	}
	var failing []product.Product
	var ids []int64
	for _, p := range products {
		if shops[p.Shop()] && p.State.Failures > 0 && !p.State.FailureAlerted && !p.Paused {
			failing = append(failing, p)
			ids = append(ids, p.ID)
		}
	}
	if err := cfg.Notifier.NotifyFailures(ctx, failing); err != nil {
		// Told after the next failure, then.
		c.Logger.Error("telling failures", "error", err)
		return
	}
	if err := c.Store.SetFailureAlerted(ctx, ids, true); err != nil {
		c.Logger.Error("recording failures as told", "error", err)
	}
}

// tellRecoveries tells the products of results that recovered from failures
// that were told.
func (c *Checker) tellRecoveries(ctx context.Context, cfg Config, results []result) {
	var recovered []product.Product
	var ids []int64
	for _, r := range results {
		if r.alert.Recovered {
			recovered = append(recovered, r.product)
			ids = append(ids, r.product.ID)
		}
	}
	if len(recovered) == 0 {
		return
	}
	if err := cfg.Notifier.NotifyRecovered(ctx, recovered); err != nil {
		c.Logger.Error("telling recoveries", "error", err)
		// Told after the next check, then.
		if err := c.Store.SetFailureAlerted(ctx, ids, true); err != nil {
			c.Logger.Error("recording recoveries as not told", "error", err)
		}
	}
}

// save saves the state of p, and obs unless nil, reporting whether it
// could.
func (c *Checker) save(ctx context.Context, log *slog.Logger, p product.Product, obs *product.Observation) bool {
	if _, err := c.Store.SaveState(ctx, p.ID, p.State, obs); err != nil {
		log.Error("saving a check", "error", err)
		return false
	}
	return true
}

// busy returns, when the product with the given ID is being checked, a
// channel closed once it is done, and nil otherwise.
func (c *Checker) busy(id int64) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checking[id]
}

// claim marks the product with the given ID as being checked, reporting
// false when it is already. release ends that.
func (c *Checker) claim(id int64) (release func(), ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, busy := c.checking[id]; busy {
		return nil, false
	}
	if c.checking == nil {
		c.checking = map[int64]chan struct{}{}
	}
	done := make(chan struct{})
	c.checking[id] = done
	return func() {
		c.mu.Lock()
		delete(c.checking, id)
		c.mu.Unlock()
		close(done)
	}, true
}

// configuration returns the current Config, reporting false when there is
// none yet.
func (c *Checker) configuration() (Config, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.config == nil {
		return Config{}, false
	}
	return *c.config, true
}

func (c *Checker) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *Checker) spreadOut(d time.Duration) time.Duration {
	if c.spread != nil {
		return c.spread(d)
	}
	// Up to a tenth either way.
	if d < 10 {
		return d
	}
	return d - d/10 + rand.N(d/5+1)
}
