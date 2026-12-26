package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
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
	// Checked is the day the price was last checked against the provider, YYYY-MM-DD; optional.
	Checked string `yaml:"checked"`
}

// SubscriptionFee is the monthly subscription fee in USD from a calendar day on (SCENARIOS SF-56).
type SubscriptionFee struct {
	From       string  `yaml:"from"`
	MonthlyUSD float64 `yaml:"monthly_usd"`
}

// yamlMidnight is what the YAML parser leaves after an unquoted date such as 2026-11-01.
const yamlMidnight = "T00:00:00Z"

// trimMidnights makes every date of the prices and the subscription a plain day.
func (c *Config) trimMidnights() {
	for i := range c.Prices {
		c.Prices[i].From = strings.TrimSuffix(c.Prices[i].From, yamlMidnight)
		c.Prices[i].Checked = strings.TrimSuffix(c.Prices[i].Checked, yamlMidnight)
	}
	for i := range c.Subscription {
		c.Subscription[i].From = strings.TrimSuffix(c.Subscription[i].From, yamlMidnight)
	}
}

// CostConfig is the prices and the subscription fee the stats cost answer reads. Load has checked every date.
func (c Config) CostConfig() model.CostConfig {
	out := model.CostConfig{Table: c.CostTable()}
	for _, s := range c.Subscription {
		out.Subscription = append(out.Subscription, model.Subscription{From: civilDay(s.From), MonthlyUSD: s.MonthlyUSD})
	}
	return out
}

// CostTable is the config's aliases and prices as the cost package reads them. Load has checked every date.
func (c Config) CostTable() model.CostTable {
	t := model.CostTable{Aliases: c.Models.Aliases, Prices: make([]model.ListPrice, 0, len(c.Prices))}
	for _, p := range c.Prices {
		from, _ := time.Parse(model.PriceDateLayout, p.From)
		checked := civilDay(p.Checked)
		t.Prices = append(t.Prices, model.ListPrice{Model: p.Model, From: from, Input: p.Input, CacheWrite: p.CacheWrite,
			CacheRead: p.CacheRead, Output: p.Output, Checked: checked})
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
		if _, err := time.Parse(model.PriceDateLayout, p.Checked); p.Checked != "" && err != nil {
			return refErr(path, pointer("/prices", ptr, "checked"), p.Checked, rulePriceDate, "not a calendar day",
				"write the day you last checked the price as YYYY-MM-DD, or leave checked out")
		}
	}
	return t.checkSubscription(c)
}

// checkSubscription refuses a fee from that is no calendar day, a second fee for one day and a fee of 0 or less.
func (t tree) checkSubscription(c Config) error {
	path := t.path(fileFanin)
	seen := map[string]bool{}
	for i, s := range c.Subscription {
		ptr := fmt.Sprint(i)
		if _, err := time.Parse(model.PriceDateLayout, s.From); err != nil {
			return refErr(path, pointer("/subscription", ptr, "from"), s.From, rulePriceDate, "not a calendar day",
				"write the first day the fee holds as YYYY-MM-DD")
		}
		if seen[s.From] {
			return refErr(path, pointer("/subscription", ptr, "from"), s.From, rulePriceDate,
				"a second fee for the same day", "keep one fee per day")
		}
		seen[s.From] = true
		if s.MonthlyUSD <= 0 {
			return refErr(path, pointer("/subscription", ptr, "monthly_usd"), fmt.Sprint(s.MonthlyUSD), ruleFee,
				"a fee of 0 or less", "write the monthly fee in USD above 0, or drop the entry")
		}
	}
	return nil
}

// civilDay is the day s names, zero for an empty or bad one (Load refuses a bad one).
func civilDay(s string) time.Time {
	t, err := time.Parse(model.PriceDateLayout, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
