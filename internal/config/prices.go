package config

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Models is the model name handling of fanin.yaml (SCENARIOS OB-12).
type Models struct {
	// Aliases maps a model name the transcript reports to its normalised name.
	Aliases map[string]string `yaml:"aliases"`
}

// Price is a model's list price in USD per million tokens of each kind, from a UTC day on (SCENARIOS OB-13).
type Price struct {
	Model      string  `yaml:"model"`
	From       string  `yaml:"from"`
	Input      float64 `yaml:"input"`
	CacheWrite float64 `yaml:"cache_write"`
	CacheRead  float64 `yaml:"cache_read"`
	Output     float64 `yaml:"output"`
}

// CostTable is the config's aliases and prices as the cost package reads them. Load has checked every date.
func (c Config) CostTable() model.CostTable {
	t := model.CostTable{Aliases: c.Models.Aliases, Prices: make([]model.ListPrice, 0, len(c.Prices))}
	for _, p := range c.Prices {
		from, _ := time.Parse(model.PriceDateLayout, p.From)
		t.Prices = append(t.Prices, model.ListPrice{Model: p.Model, From: from, Input: p.Input, CacheWrite: p.CacheWrite,
			CacheRead: p.CacheRead, Output: p.Output})
	}
	return t
}

// checkCost refuses an alias that points to itself or to another alias, a price for an alias, a from that is no
// calendar day and a model priced twice for one day.
func (t tree) checkCost(c Config) error {
	path := t.path(fileFanin)
	for _, name := range slices.Sorted(maps.Keys(c.Models.Aliases)) {
		to := c.Models.Aliases[name]
		if _, chained := c.Models.Aliases[to]; chained || to == name {
			return refErr(path, pointer("/models/aliases", name), to, ruleAlias,
				"an alias of itself or of another alias", "point it at the full model name")
		}
	}
	seen := map[string]bool{}
	for i, p := range c.Prices {
		ptr := fmt.Sprint(i)
		if to, ok := c.Models.Aliases[p.Model]; ok {
			return refErr(path, pointer("/prices", ptr, "model"), p.Model, ruleAlias,
				"an alias, not a normalised name", "price "+to+" instead")
		}
		if _, err := time.Parse(model.PriceDateLayout, p.From); err != nil {
			return refErr(path, pointer("/prices", ptr, "from"), p.From, rulePriceDate, "not a calendar day",
				"write the first day the price holds as YYYY-MM-DD")
		}
		key := p.Model + "\x00" + p.From
		if seen[key] {
			return refErr(path, pointer("/prices", ptr, "from"), p.From, rulePriceDate,
				"a second price of "+p.Model+" for the same day", "keep one price per model and day")
		}
		seen[key] = true
	}
	return nil
}
