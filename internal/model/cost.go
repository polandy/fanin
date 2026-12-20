// Package cost normalises model names and prices token counts at the list price in force on the day (SCENARIOS
// OB-12, OB-13). It reads and writes nothing.
package model

import (
	"time"
)

// PriceDateLayout is the form of a price's from date.
const PriceDateLayout = time.DateOnly

// UnknownModel is the normalised name of a ledger row without a model name.
const UnknownModel = "unknown"

// ListPrice is a model's list price in USD per million tokens of each kind, in force from a UTC day.
type ListPrice struct {
	Model      string
	From       time.Time
	Input      float64
	CacheWrite float64
	CacheRead  float64
	Output     float64
	// Checked is the day the price was last checked against the provider; zero when not recorded.
	Checked time.Time
}

// CostTable is the operator's model aliases and dated prices.
type CostTable struct {
	// Aliases maps a model name the transcript reports to its normalised name.
	Aliases map[string]string
	// Prices are the dated list prices by normalised model name.
	Prices []ListPrice
}

// Normalize is the normalised name of name: its alias target, UnknownModel when empty, else name itself.
func (t CostTable) Normalize(name string) string {
	if name == "" {
		return UnknownModel
	}
	if to, ok := t.Aliases[name]; ok {
		return to
	}
	return name
}

// USD is the list-price equivalent of c for name at time at, priced with the latest price of the normalised model
// whose day has begun. It is false when no such price exists; a count without tokens costs 0 whatever the
func (t CostTable) USD(name string, at time.Time, c TokenCount) (float64, bool) {
	if c.Total() == 0 {
		return 0, true
	}
	best, ok := t.PriceAt(name, at)
	if !ok {
		return 0, false
	}
	return c.USD(Price{Input: best.Input, CacheWrite: best.CacheWrite, CacheRead: best.CacheRead,
		Output: best.Output}), true
}

// PriceAt is the latest list price of the normalised model name whose day has begun at at.
func (t CostTable) PriceAt(name string, at time.Time) (ListPrice, bool) {
	name = t.Normalize(name)
	var best *ListPrice
	for i := range t.Prices {
		p := &t.Prices[i]
		if p.Model == name && !p.From.After(at) && (best == nil || p.From.After(best.From)) {
			best = p
		}
	}
	if best == nil {
		return ListPrice{}, false
	}
	return *best, true
}
