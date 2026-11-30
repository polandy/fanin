package model

import "testing"

func TestTokenCount(t *testing.T) {
	t.Run("OB-6_total_and_billable_weight_cached_input_apart", func(t *testing.T) {
		c := TokenCount{Input: 1000, CacheCreation: 1000, CacheRead: 1000, Output: 1000}
		if got := c.Total(); got != 4000 {
			t.Errorf("Total = %d, want 4000", got)
		}
		// input 1.0, cache creation 1.25, cache read 0.1, output 5.0 per token.
		if got := c.Billable(); got != 7350 {
			t.Errorf("Billable = %d, want 7350", got)
		}
	})
	t.Run("OB-6_add_sums_each_kind", func(t *testing.T) {
		got := TokenCount{Input: 1, CacheCreation: 2, CacheRead: 3, Output: 4}.Add(TokenCount{Input: 10, Output: 40})
		if want := (TokenCount{Input: 11, CacheCreation: 2, CacheRead: 3, Output: 44}); got != want {
			t.Errorf("Add = %+v, want %+v", got, want)
		}
	})
}
