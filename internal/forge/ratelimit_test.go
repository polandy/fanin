package forge_test

import (
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// see SCENARIOS GH-103
func TestBackoffKnown(t *testing.T) {
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	t.Run("GH-103_an_extend_that_moves_the_reset_replaces_both_values", func(t *testing.T) {
		var b forge.Backoff
		steps := []struct {
			extend, want time.Duration
			known, after bool
		}{
			{time.Minute, time.Minute, false, false},
			{50 * time.Minute, 50 * time.Minute, true, true},
			{2 * time.Minute, 50 * time.Minute, false, true},
			{time.Hour, time.Hour, false, false},
		}
		for i, s := range steps {
			b.Extend(now.Add(s.extend), s.known)
			until, known, active := b.Until(now)
			if !active || !until.Equal(now.Add(s.want)) || known != s.after {
				t.Errorf("step %d: Until = %v, known %v, active %v; want %v, known %v", i, until, known, active,
					now.Add(s.want), s.after)
			}
		}
	})

	t.Run("GH-103_only_a_known_rate_limit_is_known", func(t *testing.T) {
		if !forge.RateLimitKnown(&forge.RateLimitedError{Known: true}) {
			t.Error("a known limit is not reported known")
		}
		if forge.RateLimitKnown(&forge.RateLimitedError{}) || forge.RateLimitKnown(errors.New("other")) {
			t.Error("a guessed limit or another error is reported known")
		}
	})
}
