package shop

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// Money is an amount in hundredths of its currency, which suits every
// currency the shops read so far use.
type Money struct {
	Cents int64
	// Currency is an ISO 4217 code, e.g. EUR. It is empty when the amount
	// is unknown.
	Currency string
}

// Known reports whether m holds an amount.
func (m Money) Known() bool {
	return m.Currency != ""
}

// symbols are the currencies written with a symbol, before the amount.
var symbols = map[string]string{"EUR": "€", "GBP": "£", "USD": "$"}

// String formats m in English, e.g. €2,337.00, or 2,337.00 CHF for a
// currency without a symbol here.
func (m Money) String() string {
	if !m.Known() {
		return ""
	}
	cents := m.Cents
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	whole := strconv.FormatInt(cents/100, 10)
	var b strings.Builder
	for i, d := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	amount := fmt.Sprintf("%s%s.%02d", sign, b.String(), cents%100)
	if s, ok := symbols[m.Currency]; ok {
		return s + amount
	}
	return amount + " " + m.Currency
}

var errAmount = errors.New("not an amount")

// ParseAmount reads an amount as shops write it, in cents: "51.83",
// "1.299,99 €", "1,299.99", "2 337" or "139". A lone separator followed by
// three digits groups thousands, since prices with tenths of a cent are not a
// thing.
func ParseAmount(s string) (int64, error) {
	var digits []rune
	lastSep, seps := -1, map[rune]int{}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits = append(digits, r)
		case r == '.' || r == ',':
			if len(digits) == 0 {
				continue
			}
			seps[r]++
			lastSep = len(digits)
		case unicode.IsSpace(r) || r == '\'' || unicode.Is(unicode.Sc, r) || unicode.IsLetter(r):
			// Grouping spaces and apostrophes, currency symbols and codes.
		default:
			if r == '-' && len(digits) == 0 {
				return 0, fmt.Errorf("%w: %q is negative", errAmount, s)
			}
			return 0, fmt.Errorf("%w: %q", errAmount, s)
		}
	}
	if len(digits) == 0 {
		return 0, fmt.Errorf("%w: %q", errAmount, s)
	}

	decimals := 0
	if lastSep >= 0 {
		after := len(digits) - lastSep
		switch {
		case len(seps) == 2, after == 1, after == 2:
			// With both separators, the last one marks the decimals.
			decimals = after
		case after == 3 && seps['.']+seps[','] == 1:
			// Thousands.
		case after == 0:
			// A trailing separator, as in "72,".
		default:
			if after != 3 {
				return 0, fmt.Errorf("%w: %q", errAmount, s)
			}
		}
	}
	if decimals > 2 {
		return 0, fmt.Errorf("%w: %q has more than 2 decimals", errAmount, s)
	}
	n, err := strconv.ParseInt(string(digits), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %q", errAmount, s)
	}
	for range 2 - decimals {
		n *= 10
	}
	return n, nil
}
