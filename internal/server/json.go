package server

import (
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/settings"
	"github.com/rrvieira/pricehawk/internal/shop"
)

// The JSON forms of what the API returns. web/src/api.ts mirrors them.

type statusJSON struct {
	Configured bool       `json:"configured"`
	Checking   bool       `json:"checking"`
	Next       *time.Time `json:"next,omitempty"`
}

type moneyJSON struct {
	Cents    int64  `json:"cents"`
	Currency string `json:"currency"`
}

// toMoneyJSON returns nil for an unknown amount.
func toMoneyJSON(m shop.Money) *moneyJSON {
	if !m.Known() {
		return nil
	}
	return &moneyJSON{Cents: m.Cents, Currency: m.Currency}
}

type productJSON struct {
	ID         int64            `json:"id"`
	URL        string           `json:"url"`
	Shop       string           `json:"shop"`
	ItemID     string           `json:"itemId"`
	Name       string           `json:"name"`
	ImageURL   string           `json:"imageUrl"`
	Attributes []shop.Attribute `json:"attributes"`
	Watch      product.Watch    `json:"watch"`
	// IntervalMinutes is 0 for the default of the settings.
	IntervalMinutes int       `json:"intervalMinutes"`
	Paused          bool      `json:"paused"`
	State           stateJSON `json:"state"`
	// History is left out of the replies about a single product.
	History   []observationJSON `json:"history,omitempty"`
	CreatedAt time.Time         `json:"createdAt"`
}

type stateJSON struct {
	// Price is null when unknown, as when no offer counts.
	Price        *moneyJSON `json:"price"`
	Availability string     `json:"availability"`
	Seller       string     `json:"seller"`
	ReadAt       time.Time  `json:"readAt"`
	CheckedAt    time.Time  `json:"checkedAt"`
	NextCheck    time.Time  `json:"nextCheck"`
	// The checks in a row that failed, since when, and why the last did.
	Failures     int        `json:"failures"`
	FailingSince *time.Time `json:"failingSince,omitempty"`
	Problem      string     `json:"problem,omitempty"`
	Error        string     `json:"error,omitempty"`
}

type observationJSON struct {
	At           time.Time  `json:"at"`
	Price        *moneyJSON `json:"price"`
	Availability string     `json:"availability"`
}

func toProductJSON(p product.Product, history []product.Observation) productJSON {
	st := p.State
	j := productJSON{
		ID:              p.ID,
		URL:             p.URL,
		Shop:            p.Shop(),
		ItemID:          p.ItemID,
		Name:            p.Name,
		ImageURL:        p.ImageURL,
		Attributes:      orEmpty(p.Attributes),
		Watch:           p.Watch,
		IntervalMinutes: int(p.Interval / time.Minute),
		Paused:          p.Paused,
		State: stateJSON{
			Price:        toMoneyJSON(st.Price),
			Availability: string(st.Availability),
			Seller:       st.Seller,
			ReadAt:       st.ReadAt,
			CheckedAt:    st.CheckedAt,
			NextCheck:    st.NextCheck,
			Failures:     st.Failures,
			Problem:      string(st.Problem),
			Error:        st.Error,
		},
		CreatedAt: p.CreatedAt,
	}
	if !st.FailingSince.IsZero() {
		j.State.FailingSince = &st.FailingSince
	}
	for _, o := range history {
		j.History = append(j.History, observationJSON{At: o.At, Price: toMoneyJSON(o.Price), Availability: string(o.Availability)})
	}
	return j
}

type previewJSON struct {
	// Shop names the shop, e.g. amazon.es.
	Shop string `json:"shop"`
	// Selected is the index of the variant the link chose, or -1.
	Selected int        `json:"selected"`
	Items    []itemJSON `json:"items"`
}

type itemJSON struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	URL        string           `json:"url"`
	ImageURL   string           `json:"imageUrl"`
	Attributes []shop.Attribute `json:"attributes"`
	// Offers are best first. Partial is true when the page doesn't show
	// them: previewing URL does.
	Offers  []offerJSON `json:"offers"`
	Partial bool        `json:"partial"`
}

type offerJSON struct {
	Price        *moneyJSON `json:"price"`
	Availability string     `json:"availability"`
	// Seller is empty for the shop itself.
	Seller string `json:"seller"`
}

func toItemJSON(it shop.Item) itemJSON {
	j := itemJSON{
		ID:         it.ID,
		Name:       it.Name,
		URL:        it.URL,
		ImageURL:   it.ImageURL,
		Attributes: orEmpty(it.Attributes),
		Offers:     []offerJSON{},
		Partial:    it.Partial,
	}
	for _, o := range it.Offers {
		j.Offers = append(j.Offers, offerJSON{Price: toMoneyJSON(o.Price), Availability: string(o.Availability), Seller: o.Seller})
	}
	return j
}

// settingsJSON is the JSON form of the settings. The bot token is left out:
// Secrets tells whether it is set instead.
type settingsJSON struct {
	Settings settings.Settings `json:"settings"`
	Secrets  map[string]bool   `json:"secrets"`
	// Problems tells what keeps the settings from being used, by field.
	Problems settings.Problems `json:"problems"`
}

func settingsToJSON(st settings.Settings) settingsJSON {
	redacted, secrets := st.Redacted()
	problems := settings.Problems{}
	if _, err := st.Config(); err != nil {
		problems, _ = settings.AsProblems(err)
	}
	return settingsJSON{Settings: redacted, Secrets: secrets, Problems: problems}
}

func orEmpty(attrs []shop.Attribute) []shop.Attribute {
	if attrs == nil {
		return []shop.Attribute{}
	}
	return attrs
}
