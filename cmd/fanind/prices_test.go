package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

func TestPrices(t *testing.T) {
	t.Run("OB-9_the_config_price_table_reaches_the_api", func(t *testing.T) {
		cfg := config.Config{Prices: map[string]config.Price{"opus": {Input: 5, CacheWrite: 6.25, CacheRead: 0.5,
			Output: 25}}}
		want := map[string]model.Price{"opus": {Input: 5, CacheWrite: 6.25, CacheRead: 0.5, Output: 25}}
		if diff := cmp.Diff(want, prices(cfg)); diff != "" {
			t.Errorf("prices (-want +got):\n%s", diff)
		}
	})
}
