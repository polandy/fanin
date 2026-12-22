package config

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	costOpusName = "claude-opus-5-5"
	pricesPath   = "/prices/0"
	aliasPath    = "/models/aliases/a"
)

const pricesYAML = "models:\n  aliases:\n    opus: claude-opus-5-5\n" +
	"prices:\n  - model: claude-opus-5-5\n    from: 2026-11-01\n    input: 4\n    cache_write: 5\n" +
	"    cache_read: 0.2\n    output: 20\n"

func TestLoadPrices(t *testing.T) {
	t.Run("OB-13_dated_prices_in_usd_per_million_tokens", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + pricesYAML}))
		want := []Price{{Model: costOpusName, From: "2026-11-01", Input: 4, CacheWrite: 5, CacheRead: 0.2, Output: 20}}
		if diff := cmp.Diff(want, cfg.Prices); diff != "" {
			t.Errorf("prices (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(map[string]string{modelOpus: costOpusName}, cfg.Models.Aliases); diff != "" {
			t.Errorf("aliases (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-13_the_cost_table_carries_aliases_and_price_days", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + pricesYAML}))
		tab := cfg.CostTable()
		if got := tab.Normalize(modelOpus); got != costOpusName {
			t.Errorf("Normalize(opus) = %q", got)
		}
		if len(tab.Prices) != 1 || tab.Prices[0].From.Format("2006-01-02") != "2026-11-01" {
			t.Errorf("prices = %+v, want one from 2026-11-01", tab.Prices)
		}
	})

	t.Run("OB-13_no_price_table_leaves_every_model_unpriced", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if len(cfg.Prices) != 0 || len(cfg.Models.Aliases) != 0 {
			t.Errorf("prices = %v, aliases = %v, want none", cfg.Prices, cfg.Models.Aliases)
		}
	})

	price := func(extra string) string {
		return "prices:\n  - model: opus\n    input: 1\n    cache_write: 1\n    cache_read: 1\n    output: 1\n" + extra
	}
	for _, tc := range []struct {
		name, body, ptr string
	}{
		{"OB-13_negative_price", "prices:\n  - {model: m, from: 2026-11-01, input: -1, cache_write: 1, cache_read: 1, output: 1}\n",
			"/prices/0/input"},
		{"OB-13_missing_kind", "prices:\n  - {model: m, from: 2026-11-01, input: 1, cache_write: 1, cache_read: 1}\n",
			pricesPath},
		{"OB-13_missing_from", price(""), pricesPath},
		{"OB-13_unknown_price_key", "prices:\n  - {model: m, from: 2026-11-01, input: 1, cache_write: 1, cache_read: 1, " +
			"output: 1, " + unknownKey + ": 2}\n", pricesPath},
		{"OB-13_bad_date", "prices:\n  - {model: m, from: '1 Nov', input: 1, cache_write: 1, cache_read: 1, output: 1}\n",
			"/prices/0/from"},
		{"OB-13_impossible_date", "prices:\n  - {model: m, from: 2026-02-30, input: 1, cache_write: 1, cache_read: 1, output: 1}\n",
			"/prices/0/from"},
		{"OB-13_old_map_form", "prices:\n  opus: {input: 1, cache_write: 1, cache_read: 1, output: 1}\n", "/prices"},
		{"OB-13_same_model_and_day_twice", "prices:\n" +
			"  - {model: m, from: 2026-11-01, input: 1, cache_write: 1, cache_read: 1, output: 1}\n" +
			"  - {model: m, from: 2026-11-01, input: 2, cache_write: 2, cache_read: 2, output: 2}\n", "/prices/1/from"},
		{"OB-13_price_for_an_alias", "models:\n  aliases: {opus: claude-opus-5-5}\nprices:\n" +
			"  - {model: opus, from: 2026-11-01, input: 1, cache_write: 1, cache_read: 1, output: 1}\n", "/prices/0/model"},
		{"OB-12_alias_chain", "models:\n  aliases: {a: b, b: c}\n", aliasPath},
		{"OB-12_alias_to_itself", "models:\n  aliases: {a: a}\n", aliasPath},
		{"OB-12_empty_alias_target", "models:\n  aliases: {a: ''}\n", aliasPath},
		{"OB-12_unknown_models_key", "models:\n  " + unknownKey + ": 1\n", "/models"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + tc.body})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, s := range []string{fileFanin, tc.ptr} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not name %q", err, s)
				}
			}
		})
	}
}

func TestExamplePrices(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "config", "examples"))
	if err != nil {
		t.Fatalf("config/examples: %v", err)
	}
	tab := cfg.CostTable()
	oneEach := model.TokenCount{Input: 1_000_000, CacheCreation: 1_000_000, CacheRead: 1_000_000, Output: 1_000_000}
	launch := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	before := launch.Add(-time.Second)

	for _, tc := range []struct {
		name, model string
		at          time.Time
		want        float64
		priced      bool
	}{
		{"OB-13_opus_alias_is_priced_by_the_5_6_row_from_its_day", modelOpus, launch, 29.2, true},
		{"OB-13_sonnet_alias_is_priced_by_the_5_6_row_from_its_day", modelSonnet, launch, 14.6, true},
		{"OB-13_an_old_opus_id_before_the_day_keeps_its_price", "claude-opus-5-5", before, 29.2, true},
		{"OB-13_an_old_sonnet_id_before_the_day_keeps_its_price", "claude-sonnet-5-5", before, 14.6, true},
		{"OB-13_a_5_6_id_before_its_day_is_unpriced", "claude-opus-5-6", before, 0, false},
		{"OB-13_an_id_without_a_row_is_unpriced", "claude-mystery-1", launch, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tab.USD(tc.model, tc.at, oneEach)
			if ok != tc.priced || got != tc.want {
				t.Errorf("USD(%s, %s) = %v, %v; want %v, %v", tc.model, tc.at, got, ok, tc.want, tc.priced)
			}
		})
	}
	for alias, want := range map[string]string{modelOpus: "claude-opus-5-6", modelSonnet: "claude-sonnet-5-6"} {
		t.Run("OB-12_the_example_alias_"+alias+"_names_the_5_6_model", func(t *testing.T) {
			if got := tab.Normalize(alias); got != want {
				t.Errorf("Normalize(%s) = %q, want %q", alias, got, want)
			}
		})
	}
}
