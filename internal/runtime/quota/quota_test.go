package quota

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// usageNotice is the notice without a reset.
const usageNotice = "usage limit reached"

// TestFindNotice covers the markers and the tail window (SCENARIOS GH-64).
func TestFindNotice(t *testing.T) {
	filler := strings.Repeat("work line\n", NoticeLines)
	tests := []struct {
		name, text string
		want       bool
	}{
		{"five hour", "⏺ done\n5-hour limit reached ∙ resets 3pm\n> \n", true},
		{"weekly", "weekly limit reached ∙ resets Mon 9am", true},
		{"usage", "Usage limit reached. Try again later.", true},
		{"legacy epoch", "Claude AI usage limit reached|1765551600", true},
		{"other limit", "rate limit reached for the tool", false},
		{"plain idle", "⏺ All tests pass.\n> ", false},
		{"scrolled away", "5-hour limit reached ∙ resets 3pm\n" + filler, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, got := Find(tc.text); got != tc.want {
				t.Errorf("Find(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// TestUntilReset reads the reset in each form and bounds it (SCENARIOS GH-64).
func TestUntilReset(t *testing.T) {
	zurich := time.FixedZone("CET", 3600)
	now := time.Date(2026, 12, 12, 13, 10, 0, 0, zurich) // a Saturday
	tests := []struct {
		name, notice string
		want         time.Time
		reset        bool
	}{
		{"clock pm", "5-hour limit reached ∙ resets 3pm", time.Date(2026, 12, 12, 15, 0, 0, 0, zurich), true},
		{"clock minutes", "5-hour limit reached ∙ resets 3:30pm", time.Date(2026, 12, 12, 15, 30, 0, 0, zurich), true},
		{"24h", "5-hour limit reached ∙ resets 17:00", time.Date(2026, 12, 12, 17, 0, 0, 0, zurich), true},
		{"past clock is tomorrow, capped", "5-hour limit reached ∙ resets 1:00", now.Add(MaxWait), true},
		{"named zone", "5-hour limit reached ∙ resets 2pm (UTC)", time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC), true},
		{"epoch", fmt.Sprintf("Claude AI usage limit reached|%d", now.Add(2*time.Hour).Unix()), now.Add(2 * time.Hour), true},
		{"no reset", usageNotice, now.Add(DefaultWait), false},
		{"capped", "weekly limit reached ∙ resets Mon 9am", now.Add(MaxWait), true},
		{"past epoch", "Claude AI usage limit reached|1000000000", now.Add(MinWait), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, reset := Until(tc.notice, now)
			if !got.Equal(tc.want) || reset != tc.reset {
				t.Errorf("Until(%q) = %v, %v; want %v, %v", tc.notice, got, reset, tc.want, tc.reset)
			}
		})
	}
}

// TestLimitedError wraps ErrLimited and keeps the notice (SCENARIOS GH-64).
func TestLimitedError(t *testing.T) {
	err := fmt.Errorf("review: %w", &LimitedError{Notice: usageNotice})
	if !errors.Is(err, ErrLimited) {
		t.Fatalf("errors.Is(%v, ErrLimited) = false", err)
	}
	if n, ok := NoticeOf(err); !ok || n != usageNotice {
		t.Errorf("NoticeOf = %q, %v", n, ok)
	}
	if got := Describe(KindClaude, time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)); got != "claude quota exhausted until 14:00 UTC" {
		t.Errorf("Describe = %q", got)
	}
}
