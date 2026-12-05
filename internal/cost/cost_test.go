package cost

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
)

func day(s string) time.Time {
	t, err := time.Parse(DateLayout, s)
	if err != nil {
		panic(err)
	}
	return t
}

func table() Table {
	return Table{
		Aliases: map[string]string{"opus": "claude-opus-5-5", "sonnet": "claude-sonnet-5-5"},
		Prices: []Price{
			{Model: "claude-opus-5-5", From: day("2026-11-01"), Input: 4, CacheWrite: 5, CacheRead: 0.2, Output: 20},
			{Model: "claude-opus-5-5", From: day("2026-12-01"), Input: 2, CacheWrite: 2.5, CacheRead: 0.1, Output: 10},
		},
	}
}

func TestNormalize(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"OB-12_alias_maps_to_the_full_name", "opus", "claude-opus-5-5"},
		{"OB-12_full_name_stays", "claude-opus-5-5", "claude-opus-5-5"},
		{"OB-12_empty_name_is_unknown", "", Unknown},
		{"OB-12_name_without_alias_stays", "mystery", "mystery"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := table().Normalize(tc.in); got != tc.want {
				t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestUSD(t *testing.T) {
	use := model.TokenCount{Input: 1_000_000, CacheCreation: 1_000_000, CacheRead: 1_000_000, Output: 1_000_000}
	for _, tc := range []struct {
		name  string
		model string
		at    time.Time
		count model.TokenCount
		want  float64
		ok    bool
	}{
		{"OB-13_price_in_force_on_the_day", "opus", day("2026-11-15").Add(time.Hour), use, 29.2, true},
		{"OB-13_price_change_on_the_cutoff_day", "claude-opus-5-5", day("2026-12-01"), use, 14.6, true},
		{"OB-13_last_second_before_the_cutoff", "claude-opus-5-5", day("2026-12-01").Add(-time.Second), use, 29.2, true},
		{"OB-13_before_the_first_price_is_unpriced", "opus", day("2026-10-31"), use, 0, false},
		{"OB-13_model_without_price_is_unpriced", "mystery", day("2026-11-15"), use, 0, false},
		{"OB-13_empty_model_is_unpriced", "", day("2026-11-15"), use, 0, false},
		{"OB-13_no_tokens_cost_nothing_for_any_model", "mystery", day("2026-11-15"), model.TokenCount{}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := table().USD(tc.model, tc.at, tc.count)
			if ok != tc.ok || (ok && !near(got, tc.want)) {
				t.Errorf("USD = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func near(a, b float64) bool { d := a - b; return d < 1e-9 && d > -1e-9 }
