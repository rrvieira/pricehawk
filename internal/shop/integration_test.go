//go:build integration

package shop

import (
	"net/http"
	"testing"
)

// TestRealShops reads a product of each shop supported against the real
// sites, which tells when one of them changed its pages. Products come and
// go: if one is gone, pick another.
//
//	go test -tags integration -run TestRealShops -v ./internal/shop
func TestRealShops(t *testing.T) {
	r := NewReader(NewFetcher(http.DefaultTransport, DefaultGap))
	for _, tc := range []struct {
		name, link, id string
		// variants is the least number of variants expected.
		variants int
	}{
		{"Amazon variant", "https://www.amazon.es/dp/B0HJBHVVM2", "B0HJBHVVM2", 2},
		{"Amazon, other stores", "https://www.amazon.es/dp/B0HJ8K5MDK", "B0HJ8K5MDK", 1},
		{"UniFi", "https://eu.store.ui.com/eu/en/category/door-access-intercoms/products/ua-intercom-viewer?variant=ua-intercom-viewer", "UA-Intercom-Viewer", 2},
		{"Mauser", "https://mauser.pt/095-3179/shelly-pro-dimmer-2pm-modulo-controlador-dimmer-inteligente-para-calha-din-de-2-canais-2x200w", "095-3179", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := r.Read(t.Context(), tc.link)
			if err != nil {
				t.Fatal(err)
			}
			item, err := page.Item(tc.id)
			if err != nil {
				t.Fatalf("%v; items: %+v", err, page.Items)
			}
			if item.Name == "" || len(page.Items) < tc.variants || page.Items[page.Selected].ID != tc.id {
				t.Errorf("page = %+v, want %s named and selected, with %d variants or more", page, tc.id, tc.variants)
			}
			t.Logf("%s %v: %+v", item.Name, item.Attributes, item.Offers)
			for _, o := range item.Offers {
				if o.Availability.Buyable() && !o.Price.Known() {
					t.Errorf("offer %+v can be bought, without a price", o)
				}
			}
		})
	}
}
