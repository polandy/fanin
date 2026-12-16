package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	modelOpus   = "claude-opus-5-5"
	modelSonnet = "claude-sonnet-5-5"
)

func mergedWithDiff(min int, lines string) Event {
	return ev(min, EventMerged, func(e *Event) { e.Attrs = Attrs{AttrDiffLines: lines} })
}

// TestDeriveTokenCostSF48: see SCENARIOS SF-48. A task with two runs on two models books its tokens by model over
// every run, counts its fix rounds and reads the merged diff size; a task without a ledger has no token data.
func TestDeriveTokenCostSF48(t *testing.T) {
	t.Run("SF-48_runs_and_models_summed_with_fix_rounds_and_diff", func(t *testing.T) {
		f, _ := Derive(Input{Task: tid,
			Events: []Event{ev(0, EventTaskCreated, nil), started(1, run1), started(5, run2), nudge(6, kindFix),
				nudge(7, kindReview), nudge(8, kindSecure), mergedWithDiff(9, "42")},
			Runs: []RunInfo{{ID: run1}, {ID: run2}},
			Ledger: []LedgerRow{
				{RunID: run1, Phase: PhaseImplementation, Model: modelOpus, Count: TokenCount{Input: 100}},
				{RunID: run2, Phase: PhaseImplementation, Model: modelOpus, Count: TokenCount{Input: 50}},
				{RunID: run2, Phase: PhaseFix, Model: modelSonnet, Count: TokenCount{Input: 30}},
				{Phase: PhasePick, Model: modelSonnet, Count: TokenCount{Input: 20}},
			}})
		want := map[string]int64{modelOpus: 150, modelSonnet: 50}
		if d := cmp.Diff(want, f.ModelTokens); d != "" {
			t.Errorf("ModelTokens (-want +got):\n%s", d)
		}
		if f.BillableTokens != 200 || f.FixRounds != 2 || f.DiffLines != 42 {
			t.Errorf("tokens %d, fix rounds %d, diff %d; want 200, 2, 42", f.BillableTokens, f.FixRounds, f.DiffLines)
		}
	})
	t.Run("SF-48_no_token_data_and_no_diff", func(t *testing.T) {
		f, _ := Derive(Input{Task: tid, Events: []Event{ev(0, EventTaskCreated, nil), started(1, run1), merged(9)}})
		if f.ModelTokens != nil || f.FixRounds != 0 || f.DiffLines != DiffLinesUnknown {
			t.Errorf("facts %+v; want no model tokens, no fix round and an unknown diff", f)
		}
	})
	t.Run("SF-48_a_bad_diff_attr_is_unknown", func(t *testing.T) {
		f, _ := Derive(Input{Task: tid, Events: []Event{mergedWithDiff(9, "many")}})
		if f.DiffLines != DiffLinesUnknown {
			t.Errorf("DiffLines = %d; want unknown", f.DiffLines)
		}
	})
}

func costTask(id, project string, tokens map[string]int64, rounds int, diff int64) TaskFacts {
	f := TaskFacts{TaskID: TaskID(id), Project: project, Outcome: OutcomeMerged, ModelTokens: tokens, FixRounds: rounds,
		DiffLines: diff}
	for _, n := range tokens {
		f.BillableTokens += n
	}
	return f
}

// TestSummarizeTokenCostSF49: see SCENARIOS SF-49.
func TestSummarizeTokenCostSF49(t *testing.T) {
	tasks := []TaskFacts{
		costTask("a", "alpha", map[string]int64{modelOpus: 100}, 0, 20),
		costTask("b", "alpha", map[string]int64{modelOpus: 300, modelSonnet: 100}, 0, 500),
		costTask("c", "beta", map[string]int64{modelSonnet: 200}, 0, 10),
		costTask("d", "beta", map[string]int64{modelOpus: 400}, 1, 10),
		costTask("e", "beta", map[string]int64{modelOpus: 900}, 0, DiffLinesUnknown),
		{TaskID: "f", Project: projB, Outcome: OutcomeMerged},
		{TaskID: "g", Project: projB, Outcome: OutcomeFailed, BillableTokens: 5, ModelTokens: map[string]int64{modelOpus: 5}},
	}
	got := SummarizeTokenCost(tasks, 100)
	t.Run("SF-49_stats_per_project_and_model", func(t *testing.T) {
		if want := (TokenStat{PRs: 5, Total: 2000, Median: 400, P90: 900}); got.Overall != want {
			t.Errorf("overall = %+v; want %+v", got.Overall, want)
		}
		wantProj := []TokenGroup{
			{"beta", TokenStat{PRs: 3, Total: 1500, Median: 400, P90: 900}},
			{"alpha", TokenStat{PRs: 2, Total: 500, Median: 100, P90: 400}}}
		if d := cmp.Diff(wantProj, got.ByProject); d != "" {
			t.Errorf("by project (-want +got):\n%s", d)
		}
		wantModel := []TokenGroup{
			{modelOpus, TokenStat{PRs: 4, Total: 1700, Median: 300, P90: 900}},
			{modelSonnet, TokenStat{PRs: 2, Total: 300, Median: 100, P90: 200}}}
		if d := cmp.Diff(wantModel, got.ByModel); d != "" {
			t.Errorf("by model (-want +got):\n%s", d)
		}
	})
	t.Run("SF-49_a_task_without_token_data_is_counted_not_summed", func(t *testing.T) {
		if got.NoTokens != 1 {
			t.Errorf("NoTokens = %d; want 1", got.NoTokens)
		}
	})
	t.Run("SF-49_sonnet_candidates_are_opus_without_fix_rounds_and_a_small_known_diff", func(t *testing.T) {
		want := []SonnetCandidate{{TaskID: "a", Project: "alpha", Model: modelOpus, Tokens: 100, DiffLines: 20}}
		if d := cmp.Diff(want, got.Candidates); d != "" {
			t.Errorf("candidates (-want +got):\n%s", d)
		}
		if n := len(SummarizeTokenCost(tasks, 600).Candidates); n != 2 {
			t.Errorf("a threshold of 600 flags %d; want a and b", n)
		}
	})
	t.Run("SF-49_no_merged_task_is_empty", func(t *testing.T) {
		if e := SummarizeTokenCost(nil, 100); e.Overall.PRs != 0 || len(e.Candidates) != 0 || e.NoTokens != 0 {
			t.Errorf("empty = %+v", e)
		}
	})
}
