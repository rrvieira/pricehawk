package shop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// Amazon publishes no schema.org data. Its pages are read from what they
// show, in ways that don't depend on their language:
//
//   - The variant shown is its ASIN, in currentAsin, or in the ASIN field of
//     the buy box form for a product without variants. Linking to the parent
//     ASIN of a product shows a default variant instead, silently.
//   - The siblings of a variant, and what sets them apart, are in the data of
//     the variant picker: dimensionValuesDisplayData, variationDisplayLabels.
//   - The buy box offer is new (twister-plus-buying-options-price-data), sold
//     by the merchant-info seller and shipped by the fulfiller-info one, or
//     by the seller as well when there is none.
//   - Other offers are in the offer list, a separate page, each tagged as new
//     or used (data-aod-atc-action).
//
// Only offers sold and shipped by Amazon count. Amazon's own store sells as
// "Amazon", or "Amazon.com" on amazon.com; other Amazon stores sell as e.g.
// "Amazon UK", and their offers are tagged with that name.

// amazonStores are the currencies of the Amazon stores, by their domain
// without amazon., since the pages show only currency symbols.
var amazonStores = map[string]string{
	"es": "EUR", "de": "EUR", "fr": "EUR", "it": "EUR", "nl": "EUR", "be": "EUR", "ie": "EUR",
	"co.uk": "GBP", "com": "USD", "ca": "CAD", "com.mx": "MXN", "com.br": "BRL",
	"se": "SEK", "pl": "PLN", "com.tr": "TRY", "com.au": "AUD", "sg": "SGD", "ae": "AED", "in": "INR",
}

// amazonStore returns the store of host, such as "es" for www.amazon.es,
// reporting false when it is no Amazon store.
func amazonStore(host string) (string, bool) {
	host = strings.TrimPrefix(strings.TrimSuffix(host, "."), "www.")
	store, ok := strings.CutPrefix(host, "amazon.")
	if !ok {
		return "", false
	}
	_, known := amazonStores[store]
	return store, known
}

var asinInPath = regexp.MustCompile(`/(?:dp|gp/product|gp/aw/d|exec/obidos/ASIN)/([A-Z0-9]{10})(?:[/?]|$)`)

// amazonURL returns the plain address of the product with the given ASIN.
func amazonURL(host, asin string) string {
	return "https://" + host + "/dp/" + asin
}

func (r *Reader) readAmazon(ctx context.Context, store string, u *url.URL) (Page, error) {
	m := asinInPath.FindStringSubmatch(u.Path)
	if m == nil {
		return Page{}, fmt.Errorf("%w: the link has no product code (ASIN)", ErrNoProduct)
	}
	asin, host := m[1], u.Host
	link, _ := url.Parse(amazonURL(host, asin))

	body, _, err := r.fetcher.Get(ctx, link, "")
	if err != nil {
		return Page{}, err
	}
	doc, err := parseHTML(body)
	if err != nil {
		return Page{}, fmt.Errorf("parsing the page: %w", err)
	}

	current := jsString(body, "currentAsin")
	if current == "" {
		current = attr(find(doc, func(n *html.Node) bool { return n.Data == "input" && attr(n, "name") == "ASIN" }), "value")
	}
	title := text(find(doc, byID("productTitle")))
	if current == "" || title == "" {
		return Page{}, ErrNoProduct
	}

	item := Item{
		ID:     current,
		Name:   title,
		URL:    amazonURL(host, current),
		Offers: []Offer{},
	}
	if img := find(doc, byID("landingImage")); img != nil {
		item.ImageURL = attr(img, "data-old-hires")
		if item.ImageURL == "" {
			item.ImageURL = attr(img, "src")
		}
	}

	currency := amazonStores[store]
	buyBox, ok := amazonBuyBox(doc, store, currency)
	if ok {
		item.Offers = append(item.Offers, buyBox)
	}
	if !ok || buyBox.Seller != "" {
		// Amazon's own store may sell it too, besides who won the buy box.
		offers, err := r.amazonOffers(ctx, host, store, current, currency, item.URL)
		if err != nil {
			return Page{}, fmt.Errorf("reading the other offers: %w", err)
		}
		for _, o := range offers {
			if !ok || o != buyBox {
				item.Offers = append(item.Offers, o)
			}
		}
	}
	sortOffers(item.Offers)

	page := Page{Items: []Item{item}, Selected: 0}
	variants := amazonVariants(body)
	if attrs, ok := variants[current]; ok {
		page.Items[0].Attributes = attrs
	}
	for id, attrs := range variants.sorted() {
		if id != current {
			page.Items = append(page.Items, Item{ID: id, URL: amazonURL(host, id), Attributes: attrs, Partial: true})
		}
	}
	if current != asin {
		// The link is to the product, not to one of its variants.
		page.Selected = -1
	}
	return page, nil
}

// amazonBuyBox returns the offer of the buy box of doc, when Amazon sells
// it new and ships it.
func amazonBuyBox(doc *html.Node, store, currency string) (Offer, bool) {
	seller := offerFeature(doc, "desktop-merchant-info")
	shipper := offerFeature(doc, "desktop-fulfiller-info")
	if shipper == "" {
		// One line says "Ships from and sold by".
		shipper = seller
	}
	from, ok := amazonSeller(seller, store)
	if !ok || !isAmazon(shipper) {
		return Offer{}, false
	}

	data := find(doc, byClass("twister-plus-buying-options-price-data"))
	if data == nil {
		return Offer{}, false
	}
	var groups map[string][]struct {
		PriceAmount      json.Number `json:"priceAmount"`
		BuyingOptionType string      `json:"buyingOptionType"`
	}
	d := json.NewDecoder(strings.NewReader(rawText(data)))
	d.UseNumber()
	if d.Decode(&groups) != nil {
		return Offer{}, false
	}
	for _, opt := range groups["desktop_buybox_group_1"] {
		if opt.BuyingOptionType != "NEW" {
			continue
		}
		cents, err := ParseAmount(opt.PriceAmount.String())
		if err != nil {
			return Offer{}, false
		}
		buyable := find(doc, byID("add-to-cart-button")) != nil || find(doc, byID("buy-now-button")) != nil
		o := Offer{Price: Money{Cents: cents, Currency: currency}, Availability: OutOfStock, Seller: from}
		if buyable {
			o.Availability = InStock
		}
		return o, true
	}
	return Offer{}, false
}

// offerFeature returns the text of the offer display feature named name,
// e.g. the seller of the buy box for desktop-merchant-info.
func offerFeature(doc *html.Node, name string) string {
	for _, n := range findAll(doc, byAttr("offer-display-feature-name", name)) {
		if msg := find(n, byClass("offer-display-feature-text-message")); msg != nil {
			return text(msg)
		}
	}
	return ""
}

// amazonOffers returns the new offers of the given ASIN sold and shipped by
// Amazon, from the offer list of its page at referer.
func (r *Reader) amazonOffers(ctx context.Context, host, store, asin, currency, referer string) ([]Offer, error) {
	u, _ := url.Parse("https://" + host + "/gp/product/ajax/aodAjaxMain/?asin=" + url.QueryEscape(asin) + "&pc=dp")
	body, _, err := r.fetcher.Get(ctx, u, referer)
	if err != nil {
		return nil, err
	}
	doc, err := parseHTML(body)
	if err != nil {
		return nil, fmt.Errorf("parsing the offers: %w", err)
	}
	var offers []Offer
	for _, n := range findAll(doc, func(n *html.Node) bool {
		id := attr(n, "id")
		return id == "aod-pinned-offer" || id == "aod-offer"
	}) {
		if o, ok := amazonListedOffer(n, store, currency); ok {
			offers = append(offers, o)
		}
	}
	return offers, nil
}

// amazonListedOffer reads an offer of the offer list, when it is new and
// sold and shipped by Amazon.
func amazonListedOffer(n *html.Node, store, currency string) (Offer, bool) {
	var action struct {
		RefTag string `json:"refTag"`
	}
	atc := find(n, byAttr("data-action", "aod-atc-action"))
	if json.Unmarshal([]byte(attr(atc, "data-aod-atc-action")), &action) != nil || !strings.Contains(action.RefTag, "_new_") {
		return Offer{}, false
	}
	seller := text(find(find(n, byID("aod-offer-soldBy")), byClass("a-col-right")))
	shipper := text(find(find(n, byID("aod-offer-shipsFrom")), byClass("a-col-right")))
	from, ok := amazonSeller(seller, store)
	if !ok || !isAmazon(shipper) {
		return Offer{}, false
	}

	price := find(n, byID("aod-offer-price"))
	if price == nil {
		price = n
	}
	whole := text(find(price, byClass("a-price-whole")))
	fraction := text(find(price, byClass("a-price-fraction")))
	cents, err := ParseAmount(digitsOnly(whole) + "." + digitsOnly(fraction))
	if err != nil || whole == "" {
		return Offer{}, false
	}
	return Offer{Price: Money{Cents: cents, Currency: currency}, Availability: InStock, Seller: from}, true
}

// amazonSeller tells whether seller is Amazon, returning "" for the store
// of the page and the seller's name for another Amazon store.
func amazonSeller(seller, store string) (string, bool) {
	switch {
	case seller == "Amazon", strings.EqualFold(seller, "Amazon."+store):
		return "", true
	case isAmazon(seller):
		return seller, true
	}
	return "", false
}

// isAmazon reports whether name is that of an Amazon store: Amazon,
// Amazon.de or Amazon UK, say.
func isAmazon(name string) bool {
	rest, ok := strings.CutPrefix(name, "Amazon")
	return ok && (rest == "" || rest[0] == ' ' || rest[0] == '.')
}

// variants holds the variants of a product, by ASIN, with what sets each
// apart.
type variants map[string][]Attribute

// sorted returns the variants by ASIN, for a stable order.
func (v variants) sorted() iter.Seq2[string, []Attribute] {
	return func(yield func(string, []Attribute) bool) {
		for _, id := range slices.Sorted(maps.Keys(v)) {
			if !yield(id, v[id]) {
				return
			}
		}
	}
}

// amazonVariants reads the variant picker data of a product page.
func amazonVariants(page []byte) variants {
	var dims []string
	var labels map[string]string
	var values map[string][]string
	if json.Unmarshal(jsValue(page, "dimensions"), &dims) != nil ||
		json.Unmarshal(jsValue(page, "variationDisplayLabels"), &labels) != nil ||
		json.Unmarshal(jsValue(page, "dimensionValuesDisplayData"), &values) != nil {
		return nil
	}
	v := variants{}
	for asin, vals := range values {
		var attrs []Attribute
		for i, val := range vals {
			if i < len(dims) {
				name := labels[dims[i]]
				if name == "" {
					name = dims[i]
				}
				attrs = append(attrs, Attribute{Name: name, Value: val})
			}
		}
		v[asin] = attrs
	}
	return v
}

// jsString returns the string value of "key" : "value" in a script of
// page, or "".
func jsString(page []byte, key string) string {
	var s string
	if json.Unmarshal(jsValue(page, key), &s) != nil {
		return ""
	}
	return s
}

// jsValue returns the JSON value of the first "key" : value in the scripts
// of page that is a string, an array or an object, or nil.
func jsValue(page []byte, key string) []byte {
	quoted := []byte(`"` + key + `"`)
	for rest := page; ; {
		i := bytes.Index(rest, quoted)
		if i < 0 {
			return nil
		}
		rest = rest[i+len(quoted):]
		v := bytes.TrimLeft(rest, " \t\r\n")
		if len(v) == 0 || v[0] != ':' {
			continue
		}
		v = bytes.TrimLeft(v[1:], " \t\r\n")
		if len(v) > 0 {
			if end := valueEnd(v); end > 0 {
				return v[:end]
			}
		}
	}
}

// valueEnd returns the length of the string, array or object at the start
// of b, or -1 when it doesn't end.
func valueEnd(b []byte) int {
	switch b[0] {
	case '"':
		for i := 1; i < len(b); i++ {
			switch b[i] {
			case '\\':
				i++
			case '"':
				return i + 1
			}
		}
	case '[', '{':
		depth, inString := 0, false
		for i := 0; i < len(b); i++ {
			c := b[i]
			switch {
			case inString && c == '\\':
				i++
			case c == '"':
				inString = !inString
			case inString:
			case c == '[' || c == '{':
				depth++
			case c == ']' || c == '}':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
	}
	return -1
}

func digitsOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}
