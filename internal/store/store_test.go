package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/settings"
	"github.com/rrvieira/pricehawk/internal/shop"
)

var now = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pricehawk.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func eur(cents int64) shop.Money {
	return shop.Money{Cents: cents, Currency: "EUR"}
}

func iphone() product.Product {
	p := product.New(shop.Item{
		ID:         "B0HJBHVVM2",
		Name:       "Apple iPhone 18 Pro MAX 1 TB - preto",
		URL:        "https://www.amazon.es/dp/B0HJBHVVM2",
		ImageURL:   "https://m.media-amazon.com/images/I/71X.jpg",
		Attributes: []shop.Attribute{{Name: "Cor", Value: "Preto"}, {Name: "Tamanho", Value: "1 TB"}},
		Offers:     []shop.Offer{{Price: eur(233700), Availability: shop.InStock}},
	}, product.Watch{Stock: true, Price: true, Target: 220000}, 30*time.Minute, now)
	p.State.NextCheck = now.Add(30 * time.Minute)
	return p
}

func TestProducts(t *testing.T) {
	s, _ := open(t)
	ctx := t.Context()

	added, err := s.AddProduct(ctx, iphone())
	if err != nil {
		t.Fatal(err)
	}
	if added.ID == 0 {
		t.Fatal("no ID given")
	}
	if _, err := s.AddProduct(ctx, iphone()); !errors.Is(err, ErrDuplicate) {
		t.Errorf("adding it again = %v, want ErrDuplicate", err)
	}

	got, ok, err := s.Product(ctx, added.ID)
	if err != nil || !ok {
		t.Fatalf("Product = %v, %v", ok, err)
	}
	if !reflect.DeepEqual(got, added) {
		t.Errorf("Product =\n%+v\nwant\n%+v", got, added)
	}

	// A check that found it sold out, then one that failed.
	st, _ := got.State.Succeed(product.Reading{Availability: shop.OutOfStock}, got.Watch, now.Add(time.Hour))
	obs := &product.Observation{At: st.ReadAt, Availability: shop.OutOfStock}
	if ok, err := s.SaveState(ctx, added.ID, st, obs); !ok || err != nil {
		t.Fatalf("SaveState = %v, %v", ok, err)
	}
	st = st.Fail(shop.ErrBlocked, now.Add(2*time.Hour))
	st.NextCheck = now.Add(3 * time.Hour)
	if ok, err := s.SaveState(ctx, added.ID, st, nil); !ok || err != nil {
		t.Fatalf("SaveState = %v, %v", ok, err)
	}

	got.Watch = product.Watch{Price: true, OtherSellers: true}
	got.Interval, got.Paused = 0, true
	got.State.NextCheck = now.Add(time.Minute)
	if ok, err := s.SaveWatch(ctx, got); !ok || err != nil {
		t.Fatalf("SaveWatch = %v, %v", ok, err)
	}

	list, err := s.Products(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := added
	want.Watch, want.Interval, want.Paused = got.Watch, 0, true
	want.State = st
	want.State.NextCheck = now.Add(time.Minute)
	if len(list) != 1 || !reflect.DeepEqual(list[0], want) {
		t.Errorf("Products =\n%+v\nwant\n%+v", list, want)
	}

	histories, err := s.Histories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantHistory := []product.Observation{
		{At: now, Price: eur(233700), Availability: shop.InStock},
		{At: now.Add(time.Hour), Availability: shop.OutOfStock},
	}
	if !reflect.DeepEqual(histories[added.ID], wantHistory) {
		t.Errorf("history = %+v, want %+v", histories[added.ID], wantHistory)
	}

	next := now.Add(5 * time.Minute)
	if err := s.SetNextChecks(ctx, map[int64]time.Time{added.ID: next}); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := s.Product(ctx, added.ID); !p.State.NextCheck.Equal(next) {
		t.Errorf("next check = %v, want %v", p.State.NextCheck, next)
	}

	if ok, err := s.DeleteProduct(ctx, added.ID); !ok || err != nil {
		t.Fatalf("DeleteProduct = %v, %v", ok, err)
	}
	if ok, err := s.SaveState(ctx, added.ID, st, obs); ok || err != nil {
		t.Errorf("SaveState of a deleted product = %v, %v; want false", ok, err)
	}
	if histories, _ := s.Histories(ctx); len(histories) != 0 {
		t.Errorf("history left after deleting: %v", histories)
	}
	if ok, err := s.DeleteProduct(ctx, added.ID); ok || err != nil {
		t.Errorf("deleting it again = %v, %v; want false", ok, err)
	}
}

func TestSettings(t *testing.T) {
	s, path := open(t)
	ctx := t.Context()

	if _, found, err := s.Settings(ctx); found || err != nil {
		t.Fatalf("Settings of a new database = %v, %v; want none", found, err)
	}
	want := settings.Settings{Telegram: settings.Telegram{Token: "123:secret", ChatID: "42"}, Interval: 30}
	if err := s.SaveSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.Settings(ctx)
	if err != nil || !found || !reflect.DeepEqual(got, want) {
		t.Errorf("Settings = %+v, %v, %v; want %+v", got, found, err, want)
	}

	// It holds the bot token.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("database mode = %v, want 0600", mode)
	}
}

func TestReopen(t *testing.T) {
	s, path := open(t)
	if _, err := s.AddProduct(t.Context(), iphone()); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if list, err := s.Products(t.Context()); err != nil || len(list) != 1 {
		t.Errorf("Products after reopening = %d, %v; want 1", len(list), err)
	}
}
