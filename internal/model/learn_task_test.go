package model

import "testing"

// see SCENARIOS QL-42
func TestReviewRuleCause(t *testing.T) {
	c := ReviewRuleCause("a:b")
	t.Run("QL-42_the_key_round_trips", func(t *testing.T) {
		if rule, ok := ReviewRuleOf(c); c != "review:a:b" || !ok || rule != "a:b" {
			t.Errorf("cause %q parses to %q, %v", c, rule, ok)
		}
	})
	t.Run("QL-42_no_red_trigger_reads_it", func(t *testing.T) {
		if c.Lesson() || c.Intervention() {
			t.Errorf("Lesson %v, Intervention %v", c.Lesson(), c.Intervention())
		}
	})
	t.Run("QL-42_a_red_cause_is_no_rule", func(t *testing.T) {
		for _, other := range []RedCause{RedReview, RedLint, "review:", ""} {
			if _, ok := ReviewRuleOf(other); ok {
				t.Errorf("ReviewRuleOf(%q) ok", other)
			}
		}
	})
}
