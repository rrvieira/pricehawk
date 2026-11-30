package shop

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// readStructured reads the page at u from its schema.org data, which shops
// publish for search engines.
func (r *Reader) readStructured(ctx context.Context, u *url.URL) (Page, error) {
	body, final, err := r.fetcher.Get(ctx, u, "")
	if err != nil {
		return Page{}, err
	}
	doc, err := parseHTML(body)
	if err != nil {
		return Page{}, fmt.Errorf("parsing the page: %w", err)
	}
	page, ok := structuredPage(doc, u, final)
	if !ok {
		return Page{}, ErrNoProduct
	}
	return page, nil
}

// structuredPage reads the products of the JSON-LD of doc, the page linked
// to as link and found at final. It reports false when there is none with
// an offer.
func structuredPage(doc *html.Node, link, final *url.URL) (Page, bool) {
	var groups, products []map[string]any
	var collect func(v any)
	collect = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, e := range v {
				collect(e)
			}
		case map[string]any:
			switch {
			case isType(v, "ProductGroup"):
				groups = append(groups, v)
			case isType(v, "Product"):
				if g, ok := v["isVariantOf"].(map[string]any); ok && len(list(g["hasVariant"])) > 0 {
					groups = append(groups, g)
				} else {
					products = append(products, v)
				}
			default:
				// Products may sit in a @graph, or be the mainEntity of a
				// WebPage.
				for _, e := range v {
					collect(e)
				}
			}
		}
	}
	for _, s := range findAll(doc, func(n *html.Node) bool {
		return n.Data == "script" && strings.EqualFold(attr(n, "type"), "application/ld+json")
	}) {
		var v any
		// Some shops publish broken JSON-LD next to the good one.
		if json.Unmarshal([]byte(rawText(s)), &v) == nil {
			collect(v)
		}
	}

	var items []Item
	seen := map[string]bool{}
	add := func(it Item) {
		key := it.ID + " " + it.URL
		if !seen[key] {
			seen[key] = true
			items = append(items, it)
		}
	}
	for _, g := range groups {
		name := str(g["name"])
		var varies []string
		for _, p := range list(g["variesBy"]) {
			varies = append(varies, schemaName(str(p)))
		}
		for _, v := range list(g["hasVariant"]) {
			if m, ok := v.(map[string]any); ok {
				it := structuredItem(m, final)
				it.Attributes = variantAttributes(m, name, varies)
				if it.ImageURL == "" {
					it.ImageURL = image(g["image"], final)
				}
				add(it)
			}
		}
	}
	for _, p := range products {
		add(structuredItem(p, final))
	}

	read := false
	for _, it := range items {
		if len(it.Offers) > 0 {
			read = true
		}
	}
	if !read {
		return Page{}, false
	}

	page := Page{Items: items, Selected: -1}
	if len(items) == 1 {
		page.Selected = 0
	} else {
		for i, it := range items {
			if leadsTo(link, it.URL) {
				page.Selected = i
				break
			}
		}
	}
	return page, true
}

func structuredItem(m map[string]any, base *url.URL) Item {
	it := Item{
		Name:     strings.TrimSpace(html.UnescapeString(str(m["name"]))),
		URL:      resolve(base, str(m["url"])),
		ImageURL: image(m["image"], base),
	}
	for _, key := range []string{"sku", "gtin13", "gtin", "gtin14", "gtin12", "gtin8", "mpn", "productID"} {
		if id := strings.TrimSpace(str(m[key])); id != "" {
			it.ID = id
			break
		}
	}
	if it.URL == "" {
		it.URL = base.String()
	}
	for _, o := range list(m["offers"]) {
		if om, ok := o.(map[string]any); ok {
			if offer, ok := structuredOffer(om); ok {
				it.Offers = append(it.Offers, offer)
			}
		}
	}
	sortOffers(it.Offers)
	return it
}

// structuredOffer reads an Offer, or the lowest price of an AggregateOffer.
func structuredOffer(m map[string]any) (Offer, bool) {
	var o Offer
	price, currency := m["price"], str(m["priceCurrency"])
	if price == nil {
		price = m["lowPrice"]
	}
	if price == nil {
		// The price may only be in a specification, next to the
		// strikethrough one it replaces.
		for _, s := range list(m["priceSpecification"]) {
			spec, ok := s.(map[string]any)
			if !ok || isFormerPrice(str(spec["priceType"])) {
				continue
			}
			price = spec["price"]
			if currency == "" {
				currency = str(spec["priceCurrency"])
			}
			break
		}
	}
	if cents, err := ParseAmount(str(price)); err == nil && currency != "" {
		o.Price = Money{Cents: cents, Currency: strings.ToUpper(currency)}
	}

	switch schemaName(str(m["availability"])) {
	case "InStock", "InStoreOnly", "OnlineOnly", "LimitedAvailability":
		o.Availability = InStock
	case "PreOrder", "PreSale", "BackOrder":
		o.Availability = PreOrder
	case "OutOfStock", "SoldOut", "Discontinued":
		o.Availability = OutOfStock
	case "":
		// Some shops only say when it's not in stock.
		if !o.Price.Known() {
			return Offer{}, false
		}
		o.Availability = InStock
	default:
		o.Availability = OutOfStock
	}
	return o, true
}

// isFormerPrice reports whether a priceType is that of a price struck
// through, e.g. https://schema.org/StrikethroughPrice.
func isFormerPrice(priceType string) bool {
	switch schemaName(priceType) {
	case "StrikethroughPrice", "ListPrice", "MSRP", "SRP", "InvoicePrice":
		return true
	}
	return false
}

// variantAttributes returns what sets a variant of the group named group
// apart: its properties the group varies by, or else what its name adds to
// the group's, as in "Access Intercom Viewer / 3-Pack".
func variantAttributes(m map[string]any, group string, varies []string) []Attribute {
	var attrs []Attribute
	for _, p := range varies {
		v := m[p]
		if vm, ok := v.(map[string]any); ok {
			v = vm["name"]
			if v == nil {
				v = vm["value"]
			}
		}
		if s := strings.TrimSpace(str(v)); s != "" {
			attrs = append(attrs, Attribute{Name: titleCase(p), Value: s})
		}
	}
	if len(attrs) > 0 {
		return attrs
	}
	name := strings.TrimSpace(html.UnescapeString(str(m["name"])))
	if rest, ok := strings.CutPrefix(name, group); ok && group != "" {
		name = strings.Trim(rest, " /-–,|:")
	}
	if name == "" || name == group {
		return nil
	}
	return []Attribute{{Name: "Variant", Value: name}}
}

// leadsTo reports whether variantURL is the variant link leads to: the
// query of variantURL, such as ?variant=…, is in link, or else they have the
// same path.
func leadsTo(link *url.URL, variantURL string) bool {
	v, err := url.Parse(variantURL)
	if err != nil {
		return false
	}
	if q := v.Query(); len(q) > 0 {
		lq := link.Query()
		for k := range q {
			if lq.Get(k) != q.Get(k) {
				return false
			}
		}
		return true
	}
	return strings.TrimSuffix(v.Path, "/") == strings.TrimSuffix(link.Path, "/")
}

func isType(m map[string]any, t string) bool {
	for _, v := range list(m["@type"]) {
		if schemaName(str(v)) == t {
			return true
		}
	}
	return false
}

// schemaName returns the name of a schema.org term, without the
// https://schema.org/ it may come with.
func schemaName(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// list returns v as a list: itself if it is one, a list of it otherwise,
// and an empty one when nil.
func list(v any) []any {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		return v
	default:
		return []any{v}
	}
}

// str returns v, a string or a number, as a string.
func str(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	}
	return ""
}

func image(v any, base *url.URL) string {
	for _, e := range list(v) {
		switch e := e.(type) {
		case string:
			return resolve(base, e)
		case map[string]any:
			for _, key := range []string{"url", "contentUrl"} {
				if s := str(e[key]); s != "" {
					return resolve(base, s)
				}
			}
		}
	}
	return ""
}

func resolve(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := base.Parse(ref)
	if err != nil {
		return ""
	}
	return u.String()
}

// titleCase turns a property name such as "color" into "Color".
func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
