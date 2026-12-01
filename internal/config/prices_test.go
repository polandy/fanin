package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestLoadPrices(t *testing.T) {
	t.Run("OB-9_prices_per_model_in_usd_per_million_tokens", func(t *testing.T) {
		yaml := faninYAML + "prices:\n  claude-opus:\n    input: 5\n    cache_write: 6.25\n    cache_read: 0.5\n" +
			"    output: 25\n"
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: yaml}))
		want := map[string]Price{"claude-opus": {Input: 5, CacheWrite: 6.25, CacheRead: 0.5, Output: 25}}
		if diff := cmp.Diff(want, cfg.Prices); diff != "" {
			t.Errorf("prices (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-9_no_price_table_leaves_every_model_unpriced", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if len(cfg.Prices) != 0 {
			t.Errorf("prices = %v, want none", cfg.Prices)
		}
	})

	for _, tc := range []struct {
		name, body, ptr string
	}{
		{"OB-9_negative_price", "prices:\n  opus: {input: -1, cache_write: 1, cache_read: 1, output: 1}\n",
			"/prices/opus/input"},
		{"OB-9_missing_kind", "prices:\n  opus: {input: 1, cache_write: 1, cache_read: 1}\n", "/prices/opus"},
		{"OB-9_unknown_price_key", "prices:\n  opus: {input: 1, cache_write: 1, cache_read: 1, output: 1, " +
			unknownKey + ": 2}\n", "/prices/opus"},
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
