package stats

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestCompareWindowsSF37: see SCENARIOS SF-37. Both windows have the same length and meet at the marker; a marker
// younger than the span shrinks both so the sides stay equal; a marker at or after now has no after side.
func TestCompareWindowsSF37(t *testing.T) {
	now := queryNow
	tests := []struct {
		name    string
		at      time.Time
		span    time.Duration
		wantLen time.Duration
		wantErr error
	}{
		{name: "full span", at: now.Add(-10 * Day), span: 7 * Day, wantLen: 7 * Day},
		{name: "young marker shrinks both sides", at: now.Add(-2 * time.Hour), span: 7 * Day, wantLen: 2 * time.Hour},
		{name: "marker at now", at: now, span: 7 * Day, wantErr: ErrMarkerNotElapsed},
		{name: "marker in the future", at: now.Add(time.Hour), span: 7 * Day, wantErr: ErrMarkerNotElapsed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before, after, err := CompareWindows(tc.at, now, tc.span)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v; want %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if !before.To.Equal(tc.at) || !after.From.Equal(tc.at) {
				t.Errorf("windows %v and %v do not meet at %v", before, after, tc.at)
			}
			if got := before.To.Sub(before.From); got != tc.wantLen {
				t.Errorf("before length = %v; want %v", got, tc.wantLen)
			}
			if got := after.To.Sub(after.From); got != tc.wantLen {
				t.Errorf("after length = %v; want %v", got, tc.wantLen)
			}
		})
	}
}

// TestParseMarkerKindSF37: see SCENARIOS SF-37. An unknown kind names the valid ones.
func TestParseMarkerKindSF37(t *testing.T) {
	for _, k := range MarkerKinds {
		got, err := ParseMarkerKind(string(k))
		if err != nil || got != k {
			t.Errorf("ParseMarkerKind(%q) = %q, %v", k, got, err)
		}
	}
	if _, err := ParseMarkerKind("deploy"); !errors.Is(err, ErrUnknownMarkerKind) {
		t.Errorf("err = %v; want ErrUnknownMarkerKind", err)
	}
}

// TestParseSpanSF37: see SCENARIOS SF-37. The compare window is a fixed span; today is not one.
func TestParseSpanSF37(t *testing.T) {
	if d, err := ParseSpan(""); err != nil || d != 7*Day {
		t.Errorf("ParseSpan(\"\") = %v, %v; want 7d", d, err)
	}
	if d, err := ParseSpan("24h"); err != nil || d != Day {
		t.Errorf("ParseSpan(24h) = %v, %v", d, err)
	}
	for _, bad := range []string{"today", "3d", "x"} {
		if _, err := ParseSpan(bad); !errors.Is(err, ErrUnknownRange) {
			t.Errorf("ParseSpan(%q) err = %v; want ErrUnknownRange", bad, err)
		}
	}
}

// TestCompareSF38: see SCENARIOS SF-38. Each measure gets its value before and after with the sample sizes, a change
// and a too_little_data flag below the minimum sample on either side; the project mix counts the finished tasks.
func TestCompareSF38(t *testing.T) {
	at := ago(24 * time.Hour)
	before, after, err := CompareWindows(at, queryNow, 12*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var d Data
	add := func(id, project string, finished time.Time, cycle time.Duration) {
		d.Tasks = append(d.Tasks, TaskFacts{TaskID: model.TaskID(id), Project: project, Outcome: OutcomeMerged,
			FirstStartedAt: finished.Add(-cycle), FinishedAt: finished, Runs: 1})
	}
	add("b1", projA, at.Add(-time.Hour), 60*time.Minute)
	add("b2", projA, at.Add(-2*time.Hour), 60*time.Minute)
	add("a1", projA, at.Add(time.Hour), 30*time.Minute)
	add("a2", projB, at.Add(2*time.Hour), 30*time.Minute)
	add("old", projB, at.Add(-13*time.Hour), 5*time.Minute)

	got := CompareMeasure(MeasureCycleP50, d, before, after, 2)
	if got.Before.Samples != 2 || got.After.Samples != 2 || got.TooLittleData {
		t.Errorf("samples = %d/%d too_little_data = %t; want 2/2 false", got.Before.Samples, got.After.Samples, got.TooLittleData)
	}
	if got.Before.Value == nil || *got.Before.Value != 3600 || got.After.Value == nil || *got.After.Value != 1800 {
		t.Errorf("values = %v / %v; want 3600 / 1800", got.Before.Value, got.After.Value)
	}
	if got.Change == nil || *got.Change != -0.5 {
		t.Errorf("change = %v; want -0.5", got.Change)
	}
	if small := CompareMeasure(MeasureCycleP50, d, before, after, 3); !small.TooLittleData || small.Change != nil {
		t.Errorf("min sample 3: too_little_data = %t change = %v; want true and no change", small.TooLittleData, small.Change)
	}

	wantMix := []MixEntry{{Project: projA, Before: 2, After: 1}, {Project: projB, Before: 0, After: 1}}
	if diff := cmp.Diff(wantMix, ProjectMix(d, before, after)); diff != "" {
		t.Errorf("project mix (-want +got):\n%s", diff)
	}
}
