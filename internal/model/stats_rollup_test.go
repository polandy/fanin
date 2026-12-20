package model

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var rollupT0 = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

func rollupRow(at time.Time, project, metric, dim string, sum, count int64) RollupRow {
	return RollupRow{Start: at.Truncate(time.Hour), Project: project, Metric: metric, Dimension: dim, Sum: sum, Count: count}
}

// TestRollupSF13: see SCENARIOS SF-13, SF-33. A task counts in the hour it ends, tokens and slot seconds in the hour they
// accrue, and open tasks count nowhere.
func TestRollupSF13(t *testing.T) {
	end := rollupT0.Add(10 * time.Minute)
	later := rollupT0.Add(2 * time.Hour)
	in := RollupInput{
		Tasks: []TaskFacts{
			{TaskID: "a", Project: "p", FinishedAt: end, Outcome: OutcomeMerged, ZeroTouch: true, RedGates: 1,
				Nudges: map[string]int{"review": 2}, RealQuestions: 1, ArtefactQuestions: 3},
			{TaskID: "b", Project: "p", FinishedAt: later, Outcome: OutcomeMerged},
			{TaskID: "c", Project: "p", FinishedAt: end, Outcome: OutcomeFailed},
			{TaskID: "open", Project: "p", Outcome: OutcomeOpen},
		},
		Tokens: []TokenAt{{Project: "p", Model: "m", At: end, Count: TokenCount{Input: 100}, USD: ptr(0.25)},
			{Project: "p", Model: "m", At: end, Count: TokenCount{Input: 50}, USD: ptr(0.0000014)},
			{Project: "p", Model: "n", At: later, Count: TokenCount{Input: 7}}},
		Slots:   []SlotHour{{Hour: rollupT0.Truncate(time.Hour), Host: "h1", Busy: 30, Available: 60, Unreachable: 5}},
		Classes: []ClassHour{{Hour: rollupT0.Truncate(time.Hour), Project: "p", Class: ClassGateReturn, Busy: 20}},
	}
	got := Rollup(in, time.Time{})
	h0, h2 := rollupT0, later
	want := []RollupRow{
		rollupRow(h0, "", MetricSlotAvailable, "h1", 60, 1),
		rollupRow(h0, "", MetricSlotBusy, "h1", 30, 1),
		rollupRow(h0, "", MetricSlotUnreachable, "h1", 5, 1),
		rollupRow(h0, "p", MetricFinished, string(OutcomeFailed), 1, 1),
		rollupRow(h0, "p", MetricFinished, "merged", 1, 1),
		rollupRow(h0, "p", MetricNudges, "review", 2, 1),
		rollupRow(h0, "p", MetricQuestions, "artefact", 3, 1),
		rollupRow(h0, "p", MetricQuestions, "real", 1, 1),
		rollupRow(h0, "p", MetricRedGates, "", 1, 1),
		rollupRow(h0, "p", MetricSlotHeld, string(ClassGateReturn), 20, 1),
		rollupRow(h0, "p", MetricTokens, "m", 150, 2),
		rollupRow(h0, "p", MetricTokensKind, "m/input", 150, 2),
		rollupRow(h0, "p", MetricUSDEq, "m", 250001, 2),
		rollupRow(h0, "p", MetricZeroTouch, "", 1, 1),
		rollupRow(h2, "p", MetricFinished, "merged", 1, 1),
		rollupRow(h2, "p", MetricTokens, "n", 7, 1),
		rollupRow(h2, "p", MetricTokensKind, "n/input", 7, 1),
		rollupRow(h2, "p", MetricTokensUnpriced, "n/input", 7, 1),
		rollupRow(h2, "p", MetricZeroTouch, "", 0, 1),
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("Rollup (-want +got):\n%s", d)
	}
	if got := Rollup(in, h2); len(got) != 5 || got[0].Start.Before(h2.Truncate(time.Hour)) {
		t.Errorf("Rollup from %v = %+v; want only the later hour", h2, got)
	}
}
