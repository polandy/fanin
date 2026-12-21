package model

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// splitData: an escalated merge (sonnet then opus), a plain sonnet merge, a canceled opus task and a task without runs.
func splitData() Data {
	return Data{Tasks: []TaskFacts{
		{TaskID: "esc", Project: projA, Outcome: OutcomeMerged, FinishedAt: ago(time.Hour), Runs: 3, Size: SizeM,
			FirstReview: ReviewNotReady, BillableTokens: 7500, USDEq: usd(3),
			RunShares: []RunShare{{Model: modelS, Tokens: 1000, USDEq: usd(0.5)}, {Model: modelO, Tokens: 4000, USDEq: usd(2)},
				{Model: modelO, Tokens: 2000}}},
		{TaskID: "plain", Project: projA, Outcome: OutcomeMerged, FinishedAt: ago(time.Hour), Runs: 1, Size: SizeS,
			FirstReview: ReviewReady, BillableTokens: 3000, USDEq: usd(1),
			RunShares: []RunShare{{}, {Model: modelS, Tokens: 3000, USDEq: usd(1)}}},
		{TaskID: "dropped", Project: projA, Outcome: OutcomeCanceled, FinishedAt: ago(time.Hour), Runs: 1, Size: SizeL,
			FirstReview: ReviewNotReady, RunShares: []RunShare{{Model: modelO, Tokens: 900}}},
		{TaskID: "bare", Project: projA, Outcome: OutcomeMerged, FinishedAt: ago(time.Hour), Runs: 1},
	}}
}

func splitValues(m Measure, by Dimension) map[string]string {
	got := map[string]string{}
	for _, g := range Breakdown(m, by, splitData(), Range24h.Window(queryNow).Whole()) {
		got[g.Key] = f64(g.Value.Value)
	}
	return got
}

// TestBreakdownByModelAndSizeSF62: see SCENARIOS SF-62.
func TestBreakdownByModelAndSizeSF62(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    Measure
		by   Dimension
		want map[string]string
	}{
		{"tokens_per_run_model", MeasureTokensPerMerge, DimModel, map[string]string{modelS: "2000", modelO: "6000"}},
		{"runs_by_first_model", MeasureRunsPerMerge, DimModel, map[string]string{modelS: "2", TokenModelUnknown: "1"}},
		{"first_review_by_first_model", MeasureFirstReview, DimModel, map[string]string{modelS: "0.5", modelO: "0"}},
		{"tokens_by_size", MeasureTokensPerMerge, DimSize, map[string]string{"S": "3000", "M": "7500", sizeUnknown: "0"}},
		{"runs_by_size", MeasureRunsPerMerge, DimSize, map[string]string{"S": "1", "M": "3", sizeUnknown: "1"}},
		{"first_review_by_size", MeasureFirstReview, DimSize, map[string]string{"S": "1", "M": "0", "L": "0"}},
	} {
		t.Run("SF-62_"+tc.name, func(t *testing.T) {
			got := splitValues(tc.m, tc.by)
			for k, v := range got {
				// A group without a candidate has no value.
				if _, ok := tc.want[k]; !ok && v == f64(nil) {
					delete(got, k)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("%s by %s (-want +got):\n%s", tc.m, tc.by, diff)
			}
		})
	}
}

// TestBreakdownByModelUSDSF62: see SCENARIOS SF-62. A model with an unpriced run has no USD figure.
func TestBreakdownByModelUSDSF62(t *testing.T) {
	got := map[string]*float64{}
	for _, g := range Breakdown(MeasureTokensPerMerge, DimModel, splitData(), Range24h.Window(queryNow).Whole()) {
		got[g.Key] = g.USD
	}
	if diff := cmp.Diff(map[string]*float64{modelS: usd(0.75), modelO: nil}, got); diff != "" {
		t.Errorf("usd per merged PR by model (-want +got):\n%s", diff)
	}
}

// TestParseDimensionSplitSF62: see SCENARIOS SF-62.
func TestParseDimensionSplitSF62(t *testing.T) {
	for _, m := range []Measure{MeasureTokensPerMerge, MeasureFirstReview, MeasureRunsPerMerge} {
		for _, by := range []Dimension{DimModel, DimSize} {
			if d, err := ParseDimension(m, string(by)); err != nil || d != by {
				t.Errorf("ParseDimension(%s, %s) = %q, %v; want it", m, by, d, err)
			}
		}
	}
	for _, m := range []Measure{MeasureTokens, MeasureMerged} {
		if _, err := ParseDimension(m, string(DimSize)); !errors.Is(err, ErrUnknownDimension) {
			t.Errorf("ParseDimension(%s, size) = %v; want ErrUnknownDimension", m, err)
		}
	}
}

// TestRunModelWorkerPhasesSF62: see SCENARIOS SF-62. Review and arbiter rows on a run never name its model.
func TestRunModelWorkerPhasesSF62(t *testing.T) {
	row := func(run RunID, p Phase, m string, n int64) LedgerRow {
		return LedgerRow{RunID: run, Phase: p, Model: m, Count: TokenCount{Input: n}}
	}
	const run2 = RunID("t1-2")
	_, runs := Derive(Input{Task: tid, Events: []Event{merged(1)}, Runs: []RunInfo{{ID: run1}, {ID: run2}},
		Ledger: []LedgerRow{row(run1, PhaseImplementation, modelS, 1000), row(run1, PhaseReview, modelO, 5000),
			row(run2, PhaseReview, modelO, 700)}})
	got := []RunShare{{Model: runs[0].Model, Tokens: runs[0].BillableTokens}, {Model: runs[1].Model, Tokens: runs[1].BillableTokens}}
	if diff := cmp.Diff([]RunShare{{Model: modelS, Tokens: 6000}, {Tokens: 700}}, got); diff != "" {
		t.Errorf("model and tokens per run (-want +got):\n%s", diff)
	}
}

// TestStartModelSkipsUnnamedRunSF62: see SCENARIOS SF-62. A run with review tokens only does not name the start model.
func TestStartModelSkipsUnnamedRunSF62(t *testing.T) {
	d := Data{Tasks: []TaskFacts{{TaskID: "t", Outcome: OutcomeMerged, FinishedAt: ago(time.Hour), Runs: 2,
		RunShares: []RunShare{{Tokens: 700}, {Model: modelS, Tokens: 10}}}}}
	got := Breakdown(MeasureRunsPerMerge, DimModel, d, Range24h.Window(queryNow).Whole())
	if len(got) != 1 || got[0].Key != modelS {
		t.Errorf("groups = %+v; want only %s", got, modelS)
	}
}
