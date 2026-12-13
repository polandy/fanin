package quota

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const modelSonnet = "sonnet"

var usageNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

const goodReading = `{"windows":[
 {"name":"five_hour","used_pct":40,"resets_at":"2026-12-13T15:00:00Z"},
 {"name":"weekly","used_pct":90,"resets_at":"2026-12-17T08:00:00Z"},
 {"name":"weekly","used_pct":99,"resets_at":"2026-12-17T08:00:00Z","model":"opus"}]}`

// TestParseReading covers SCENARIOS QD-2: a full reading parses; anything else is unknown, never plenty.
func TestParseReading(t *testing.T) {
	t.Run("QD-2_a_reading_with_both_windows_parses", func(t *testing.T) {
		r, err := ParseReading([]byte(goodReading))
		if err != nil {
			t.Fatal(err)
		}
		want := Reading{Windows: []Window{
			{Name: WindowFiveHour, UsedPct: 40, ResetsAt: time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)},
			{Name: WindowWeekly, UsedPct: 90, ResetsAt: time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)},
			{Name: WindowWeekly, UsedPct: 99, ResetsAt: time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC), Model: "opus"},
		}}
		if diff := cmp.Diff(want, r); diff != "" {
			t.Errorf("reading (-want +got):\n%s", diff)
		}
	})
	for _, tc := range []struct{ name, out string }{
		{"QD-2_not_json_is_unknown", "5h: 40%"},
		{"QD-2_empty_output_is_unknown", ""},
		{"QD-2_a_missing_five_hour_window_is_unknown", `{"windows":[{"name":"weekly","used_pct":1,"resets_at":"2026-12-17T08:00:00Z"}]}`},
		{"QD-2_a_missing_weekly_window_is_unknown", `{"windows":[{"name":"five_hour","used_pct":1,"resets_at":"2026-12-13T15:00:00Z"}]}`},
		{"QD-2_used_pct_above_100_is_unknown", `{"windows":[{"name":"five_hour","used_pct":101,"resets_at":"2026-12-13T15:00:00Z"},{"name":"weekly","used_pct":1,"resets_at":"2026-12-17T08:00:00Z"}]}`},
		{"QD-2_negative_used_pct_is_unknown", `{"windows":[{"name":"five_hour","used_pct":-1,"resets_at":"2026-12-13T15:00:00Z"},{"name":"weekly","used_pct":1,"resets_at":"2026-12-17T08:00:00Z"}]}`},
		{"QD-2_a_missing_reset_is_unknown", `{"windows":[{"name":"five_hour","used_pct":1},{"name":"weekly","used_pct":1,"resets_at":"2026-12-17T08:00:00Z"}]}`},
		{"QD-2_an_unknown_window_is_unknown", `{"windows":[{"name":"daily","used_pct":1,"resets_at":"2026-12-13T15:00:00Z"},{"name":"five_hour","used_pct":1,"resets_at":"2026-12-13T15:00:00Z"},{"name":"weekly","used_pct":1,"resets_at":"2026-12-17T08:00:00Z"}]}`},
		{"QD-2_an_unknown_key_is_unknown", `{"windows":[],"extra":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseReading([]byte(tc.out)); !errors.Is(err, ErrUsageUnknown) {
				t.Errorf("ParseReading(%q) = %v, want ErrUsageUnknown", tc.out, err)
			}
		})
	}
}

// TestShortfall covers SCENARIOS QD-3: the runway of a window is its unused share of the capacity; a model-scoped
// window applies only to its model, and the latest reset of the short windows is the wait.
func TestShortfall(t *testing.T) {
	r, err := ParseReading([]byte(goodReading))
	if err != nil {
		t.Fatal(err)
	}
	c := Capacity{FiveHour: 10_000_000, Weekly: 100_000_000}
	for _, tc := range []struct {
		name  string
		model string
		need  int64
		want  Shortfall
		short bool
	}{
		{"QD-3_need_within_both_runways_starts", modelSonnet, 6_000_000, Shortfall{}, false},
		{"QD-3_need_above_the_five_hour_runway_waits_for_its_reset", modelSonnet, 6_000_001,
			Shortfall{Window: WindowFiveHour, Runway: 6_000_000, Need: 6_000_001, Until: r.Windows[0].ResetsAt}, true},
		{"QD-3_need_above_both_waits_for_the_later_reset", modelSonnet, 20_000_000,
			Shortfall{Window: WindowWeekly, Runway: 10_000_000, Need: 20_000_000, Until: r.Windows[1].ResetsAt}, true},
		{"QD-3_a_model_scoped_window_applies_to_its_model", "claude-opus-4", 2_000_000,
			Shortfall{Window: WindowWeekly, Runway: 1_000_000, Need: 2_000_000, Until: r.Windows[2].ResetsAt}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, short := r.Short(tc.model, tc.need, c)
			if short != tc.short || got != tc.want {
				t.Errorf("Short = %+v, %v; want %+v, %v", got, short, tc.want, tc.short)
			}
		})
	}
	t.Run("QD-8_windows_past_the_warn_share", func(t *testing.T) {
		got := r.Over(80)
		if len(got) != 2 || got[0].UsedPct != 90 || got[1].Model != "opus" {
			t.Errorf("Over(80) = %+v, want the two weekly windows", got)
		}
		if got := r.Over(100); len(got) != 0 {
			t.Errorf("Over(100) = %+v, want none", got)
		}
	})
	t.Run("QD-5_texts_name_window_runway_need_and_reset", func(t *testing.T) {
		s := Shortfall{Window: WindowFiveHour, Runway: 1_200_000, Need: 3_000_000, Until: r.Windows[0].ResetsAt}
		if got, want := s.Describe(KindClaude), "claude five_hour runway 1200000 tokens below need 3000000, waits until 15:00 UTC"; got != want {
			t.Errorf("Describe = %q, want %q", got, want)
		}
		if got, want := DescribeUnknown(KindClaude, usageNow.Add(DefaultRecheckForTest)), "claude usage unknown, read again at 12:10 UTC"; got != want {
			t.Errorf("DescribeUnknown = %q, want %q", got, want)
		}
		if got, want := DescribeWarning(KindClaude, r.Windows[2]), "claude weekly (opus) at 99% of its window, resets 08:00 UTC"; got != want {
			t.Errorf("DescribeWarning = %q, want %q", got, want)
		}
	})
}

// DefaultRecheckForTest is the config default recheck the texts are checked with.
const DefaultRecheckForTest = 10 * time.Minute
