package model

import (
	"testing"
	"time"
)

const (
	costOpusName     = "claude-opus-5-5"
	costUnpricedName = "mystery"
)

func costDay(s string) time.Time {
	t, err := time.Parse(PriceDateLayout, s)
	if err != nil {
		panic(err)
	}
	return t
}

func costTable() CostTable {
	return CostTable{
		Aliases: map[string]string{testModel: costOpusName, "sonnet": "claude-sonnet-5-5"},
		Prices: []ListPrice{
			{Model: costOpusName, From: costDay("2026-11-01"), Input: 4, CacheWrite: 5, CacheRead: 0.2, Output: 20},
			{Model: costOpusName, From: costDay("2026-12-01"), Input: 2, CacheWrite: 2.5, CacheRead: 0.1, Output: 10},
		},
	}
}

func TestNormalize(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"OB-12_alias_maps_to_the_full_name", testModel, costOpusName},
		{"OB-12_full_name_stays", costOpusName, costOpusName},
		{"OB-12_empty_name_is_unknown", "", UnknownModel},
		{"OB-12_name_without_alias_stays", costUnpricedName, costUnpricedName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := costTable().Normalize(tc.in); got != tc.want {
				t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestUSD(t *testing.T) {
	use := TokenCount{Input: 1_000_000, CacheCreation: 1_000_000, CacheRead: 1_000_000, Output: 1_000_000}
	for _, tc := range []struct {
		name  string
		model string
		at    time.Time
		count TokenCount
		want  float64
		ok    bool
	}{
		{"OB-13_price_in_force_on_the_day", testModel, costDay("2026-11-15").Add(time.Hour), use, 29.2, true},
		{"OB-13_price_change_on_the_cutoff_day", costOpusName, costDay("2026-12-01"), use, 14.6, true},
		{"OB-13_last_second_before_the_cutoff", costOpusName, costDay("2026-12-01").Add(-time.Second), use, 29.2, true},
		{"OB-13_before_the_first_price_is_unpriced", testModel, costDay("2026-10-31"), use, 0, false},
		{"OB-13_model_without_price_is_unpriced", costUnpricedName, costDay("2026-11-15"), use, 0, false},
		{"OB-13_empty_model_is_unpriced", "", costDay("2026-11-15"), use, 0, false},
		{"OB-13_no_tokens_cost_nothing_for_any_model", costUnpricedName, costDay("2026-11-15"), TokenCount{}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := costTable().USD(tc.model, tc.at, tc.count)
			if ok != tc.ok || (ok && !near(got, tc.want)) {
				t.Errorf("USD = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func near(a, b float64) bool { d := a - b; return d < 1e-9 && d > -1e-9 }
