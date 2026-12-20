package config

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const subscriptionYAML = "subscription:\n  - {from: 2026-01-01, monthly_usd: 100}\n  - {from: 2026-03-01, monthly_usd: 200}\n"

// TestLoadSubscriptionSF56: see SCENARIOS SF-56. The dated subscription fee and a price's checked day load, reach
// the cost config and reload live.
func TestLoadSubscriptionSF56(t *testing.T) {
	body := faninYAML + subscriptionYAML + "prices:\n  - {model: m, from: 2026-11-01, input: 1, cache_write: 1, " +
		"cache_read: 1, output: 1, checked: 2026-12-05}\n"
	cfg, _ := mustLoad(t, with(map[string]string{fileFanin: body}))
	cc := cfg.CostConfig()
	if len(cc.Subscription) != 2 || cc.Subscription[1].MonthlyUSD != 200 ||
		!cc.Subscription[1].From.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("SF-56: subscription = %+v; want two fees, 200 from 1 March", cc.Subscription)
	}
	if len(cc.Table.Prices) != 1 || cc.Table.Prices[0].Checked.Format(time.DateOnly) != "2026-12-05" {
		t.Errorf("SF-56: prices = %+v; want checked 2026-12-05", cc.Table.Prices)
	}
	plain, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML}))
	if got := Diff(plain, cfg); !slices.Contains(got, Change{Key: "subscription", Class: ClassLive}) {
		t.Errorf("SF-56: diff = %+v; want prices and subscription live", got)
	}
	if cc := plain.CostConfig(); cc.Subscription != nil {
		t.Errorf("SF-56: no subscription = %+v; want none", cc.Subscription)
	}
}

// TestLoadSubscriptionRefusesSF56: see SCENARIOS SF-56. A duplicate from, a fee of 0 or less and a bad date are
// refused naming the key, the value and the fix, so a reload with one keeps the running config.
func TestLoadSubscriptionRefusesSF56(t *testing.T) {
	for _, tc := range []struct {
		name, body, ptr, value string
	}{
		{"duplicate_from", "subscription:\n  - {from: 2026-01-01, monthly_usd: 100}\n  - {from: 2026-01-01, monthly_usd: 200}\n",
			"/subscription/1/from", "2026-01-01"},
		{"zero_fee", "subscription:\n  - {from: 2026-01-01, monthly_usd: 0}\n", "/subscription/0/monthly_usd", ""},
		{"negative_fee", "subscription:\n  - {from: 2026-01-01, monthly_usd: -5}\n", "/subscription/0/monthly_usd", ""},
		{"bad_date", "subscription:\n  - {from: '1 Jan', monthly_usd: 100}\n", "/subscription/0/from", ""},
		{"impossible_date", "subscription:\n  - {from: 2026-02-30, monthly_usd: 100}\n", "/subscription/0/from",
			"2026-02-30"},
		{"missing_fee", "subscription:\n  - {from: 2026-01-01}\n", "/subscription/0", ""},
		{"unexpected_field", "subscription:\n  - {from: 2026-01-01, monthly_usd: 1, " + unknownKey + ": 2}\n",
			"/subscription/0", ""},
		{"bad_checked", "prices:\n  - {model: m, from: 2026-11-01, input: 1, cache_write: 1, cache_read: 1, output: 1, " +
			"checked: 2026-13-01}\n", "/prices/0/checked", "2026-13-01"},
	} {
		t.Run("SF-56_"+tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + tc.body})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, s := range []string{fileFanin, tc.ptr, tc.value} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not name %q", err, s)
				}
			}
		})
	}
}
