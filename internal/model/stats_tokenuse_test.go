package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	modelOpus   = "claude-opus-5-5"
	modelSonnet = "claude-sonnet-5-5"
)

func mergedWith(diff string) Event {
	return ev(50, EventMerged, func(e *Event) {
		if diff != "" {
			e.Attrs = Attrs{AttrDiffLines: diff}
		}
	})
}

// TestDeriveTokenUse covers SCENARIOS SF-43.
func TestDeriveTokenUse(t *testing.T) {
	t.Run("SF-43_several_runs_mixed_models", func(t *testing.T) {
		got, runs := Derive(Input{
			Task:   tid,
			Events: []Event{started(1, run1), started(20, run2), nudge(10, kindFix), nudge(11, string(NudgeKindStall)), mergedWith("42")},
			Ledger: []LedgerRow{
				{RunID: run1, Phase: PhaseImplementation, Model: modelOpus, Count: TokenCount{Input: 1000}},
				{RunID: run2, Phase: PhaseFix, Model: modelSonnet, Count: TokenCount{Input: 300, Output: 100}},
				{Phase: PhaseReview, Model: modelSonnet, Count: TokenCount{Input: 5000}},
			},
		})
		if got.BillableTokens != 1000+300+500+5000 {
			t.Errorf("BillableTokens = %d, want the sum over all runs and the review", got.BillableTokens)
		}
		if got.Model != modelOpus || got.FixRounds != 1 || got.DiffLines != 42 {
			t.Errorf("model, fix rounds, diff = %q, %d, %d; want %q, 1, 42", got.Model, got.FixRounds, got.DiffLines, modelOpus)
		}
		if len(runs) != 0 {
			t.Errorf("runs = %d without run infos, want 0", len(runs))
		}
	})
	t.Run("SF-43_no_token_data", func(t *testing.T) {
		got, _ := Derive(Input{Task: tid, Events: []Event{started(1, run1), mergedWith("")}})
		if got.BillableTokens != 0 || got.Model != "" || got.DiffLines != DiffUnknown {
			t.Errorf("tokens, model, diff = %d, %q, %d; want 0, empty, %d", got.BillableTokens, got.Model, got.DiffLines, DiffUnknown)
		}
	})
	t.Run("SF-43_unreadable_diff_attr_is_unknown", func(t *testing.T) {
		got, _ := Derive(Input{Task: tid, Events: []Event{mergedWith("many")}})
		if got.DiffLines != DiffUnknown {
			t.Errorf("DiffLines = %d, want %d", got.DiffLines, DiffUnknown)
		}
	})
}

func mergedFact(id, project, mdl string, tokens int64, fix, diff int) TaskFacts {
	return TaskFacts{TaskID: TaskID(id), Project: project, Outcome: OutcomeMerged, FinishedAt: at(10), Model: mdl,
		BillableTokens: tokens, FixRounds: fix, DiffLines: diff}
}

// TestComputeTokenUse covers SCENARIOS SF-44.
func TestComputeTokenUse(t *testing.T) {
	tasks := []TaskFacts{
		mergedFact("a", "p", modelOpus, 100, 0, 20),
		mergedFact("b", "p", modelOpus, 300, 0, 400),
		mergedFact("c", "p", modelOpus, 200, 1, 20),
		mergedFact("d", "q", modelSonnet, 50, 0, 20),
		mergedFact("e", "q", modelOpus, 900, 0, DiffUnknown),
		mergedFact("f", "q", "", 0, 0, 5),
		{TaskID: "g", Project: "q", Outcome: OutcomeFailed, FinishedAt: at(10), Model: modelOpus, BillableTokens: 7},
	}
	got := ComputeTokenUse(tasks, Window{From: at(0), To: at(20)}.Whole(), 100)
	f := func(v float64) *float64 { return &v }
	want := TokenUse{
		All: TokenGroup{Key: "", Merged: 6, WithTokens: 5, Total: 1550, P50: f(200), P90: f(900)},
		Projects: []TokenGroup{
			{Key: "p", Merged: 3, WithTokens: 3, Total: 600, P50: f(200), P90: f(300)},
			{Key: "q", Merged: 3, WithTokens: 2, Total: 950, P50: f(50), P90: f(900)},
		},
		Models: []TokenGroup{
			{Key: modelOpus, Merged: 4, WithTokens: 4, Total: 1500, P50: f(200), P90: f(900)},
			{Key: modelSonnet, Merged: 1, WithTokens: 1, Total: 50, P50: f(50), P90: f(50)},
			{Key: ModelUnknown, Merged: 1},
		},
		Candidates: []SonnetCandidate{{TaskID: "a", Project: "p", Model: modelOpus, DiffLines: 20, Tokens: 100}},
		MaxDiff:    100,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("token use (-want +got):\n%s", diff)
	}
	if empty := ComputeTokenUse(nil, Window{From: at(0), To: at(20)}.Whole(), 100); empty.All.P50 != nil || empty.All.Merged != 0 {
		t.Errorf("no tasks gave %+v, want no figures", empty.All)
	}
}
