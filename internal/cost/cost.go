// Package cost normalises model names and prices token counts at the list price in force on the day (SCENARIOS
// OB-12, OB-13). It reads and writes nothing.
package cost

import (
	"time"

	"github.com/polandy/fanin/internal/model"
)

// DateLayout is the form of a price's from date.
const DateLayout = time.DateOnly

// Unknown is the normalised name of a ledger row without a model name.
const Unknown = "unknown"

// Price is a model's list price in USD per million tokens of each kind, in force from a UTC day.
type Price struct {
	Model      string
	From       time.Time
	Input      float64
	CacheWrite float64
	CacheRead  float64
	Output     float64
}

// Table is the operator's model aliases and dated prices.
type Table struct {
	// Aliases maps a model name the transcript reports to its normalised name.
	Aliases map[string]string
	// Prices are the dated list prices by normalised model name.
	Prices []Price
}

// Normalize is the normalised name of name: its alias target, Unknown when empty, else name itself.
func (t Table) Normalize(name string) string {
	if name == "" {
		return Unknown
	}
	if to, ok := t.Aliases[name]; ok {
		return to
	}
	return name
}

// USD is the list-price equivalent of c for name at time at, priced with the latest price of the normalised model
// whose day has begun. It is false when no such price exists; a count without tokens costs 0 whatever the model.
func (t Table) USD(name string, at time.Time, c model.TokenCount) (float64, bool) {
	if c.Total() == 0 {
		return 0, true
	}
	name = t.Normalize(name)
	var best *Price
	for i := range t.Prices {
		p := &t.Prices[i]
		if p.Model == name && !p.From.After(at) && (best == nil || p.From.After(best.From)) {
			best = p
		}
	}
	if best == nil {
		return 0, false
	}
	return c.USD(model.Price{Input: best.Input, CacheWrite: best.CacheWrite, CacheRead: best.CacheRead,
		Output: best.Output}), true
}
