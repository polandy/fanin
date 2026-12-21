package model

import (
	"math"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func waitInput(extra ...Event) Input {
	evs := []Event{started(0, run1), state(1, TaskQueued, TaskRunning)}
	evs = append(evs, extra...)
	return Input{Task: tid, Events: evs, Runs: []RunInfo{{ID: run1}},
		Ledger: []LedgerRow{{RunID: run1, Phase: PhaseImplementation, Model: modelBig, Calls: 10,
			Count: TokenCount{CacheCreation: 100_000, CacheRead: 900_000}}}}
}

func bigPrices() CostTable {
	return CostTable{Prices: []ListPrice{{Model: modelBig, From: base.Add(-24 * time.Hour), CacheWrite: 10, CacheRead: 1}}}
}

// TestCacheLossesTTLSF45: see SCENARIOS SF-45. A wait longer than the TTL loses the cache, one at or below it keeps it.
func TestCacheLossesTTLSF45(t *testing.T) {
	ask, answer := func(min int) Event { return question(min, EventQuestionAsked, string(QuestionReal)) },
		func(min int) Event { return question(min, EventQuestionAnswered, string(QuestionReal)) }
	tests := []struct {
		name      string
		ttl       time.Duration
		waitMin   int
		wantWaits int
		wantLost  int
	}{
		{"shorter than five minutes", 5 * time.Minute, 4, 1, 0},
		{"exactly the TTL", 5 * time.Minute, 5, 1, 0},
		{"longer than five minutes", 5 * time.Minute, 6, 1, 1},
		{"thirty minutes against one hour", time.Hour, 30, 1, 0},
		{"ninety minutes against one hour", time.Hour, 90, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := waitInput(ask(10), answer(10+tt.waitMin))
			got := CacheLosses(in, tt.ttl, bigPrices())
			if len(got) != 1 {
				t.Fatalf("CacheLosses = %+v; want one run row", got)
			}
			if got[0].Waits != tt.wantWaits || got[0].Lost != tt.wantLost {
				t.Errorf("waits/lost = %d/%d; want %d/%d", got[0].Waits, got[0].Lost, tt.wantWaits, tt.wantLost)
			}
			if tt.wantLost == 0 && (got[0].USD == nil || *got[0].USD != 0) {
				t.Errorf("USD = %v; want 0 when nothing was lost", got[0].USD)
			}
		})
	}
}

// TestCacheLossesKindsSF45: see SCENARIOS SF-45. Owner questions, gating stretches and requeue gaps all count as idle
// waits; an artefact question does not.
func TestCacheLossesKindsSF45(t *testing.T) {
	in := waitInput(
		question(10, EventQuestionAsked, string(QuestionReal)), question(20, EventQuestionAnswered, string(QuestionReal)),
		question(21, EventQuestionAsked, string(QuestionArtefact)), question(40, EventQuestionAnswered, string(QuestionArtefact)),
		state(50, TaskRunning, TaskGating), state(58, TaskGating, TaskRunning),
		state(60, TaskRunning, TaskQueued), state(61, TaskQueued, TaskRunning))
	got := CacheLosses(in, 5*time.Minute, bigPrices())
	if len(got) != 1 {
		t.Fatalf("CacheLosses = %+v; want one run row", got)
	}
	want := []CacheWaitKind{WaitOwner, WaitCI}
	if diff := cmp.Diff(want, got[0].LostKinds); diff != "" {
		t.Errorf("lost kinds mismatch (-want +got):\n%s", diff)
	}
	if got[0].Waits != 3 || got[0].WaitSeconds != (10+8+1)*60 {
		t.Errorf("waits/seconds = %d/%d; want 3/%d", got[0].Waits, got[0].WaitSeconds, 19*60)
	}
}

// TestCacheLossesPriceSF45: see SCENARIOS SF-45. The estimate is the run's mean context per call, times the cache
// write price minus the cache read price of its model, per lost wait.
func TestCacheLossesPriceSF45(t *testing.T) {
	tests := []struct {
		name   string
		prices CostTable
		want   *float64
	}{
		{"model price", bigPrices(), usd(2 * 100_000 * 9 / 1e6)},
		{"other model price", CostTable{Prices: []ListPrice{{Model: modelBig, From: base.Add(-time.Hour), CacheWrite: 3.75, CacheRead: 0.3}}},
			usd(2 * 100_000 * 3.45 / 1e6)},
		{"no price", CostTable{}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := waitInput(question(10, EventQuestionAsked, string(QuestionReal)),
				question(20, EventQuestionAnswered, string(QuestionReal)),
				question(30, EventQuestionAsked, string(QuestionReal)), question(45, EventQuestionAnswered, string(QuestionReal)))
			got := CacheLosses(in, 5*time.Minute, tt.prices)
			if len(got) != 1 || got[0].Lost != 2 {
				t.Fatalf("CacheLosses = %+v; want one row with two lost waits", got)
			}
			switch {
			case tt.want == nil && got[0].USD != nil:
				t.Errorf("USD = %v; want nil without a price", *got[0].USD)
			case tt.want != nil && (got[0].USD == nil || math.Abs(*got[0].USD-*tt.want) > 1e-9):
				t.Errorf("USD = %v; want %v", got[0].USD, *tt.want)
			}
		})
	}
}

// TestCacheLossesNoLossSF45: see SCENARIOS SF-45. A run without any wait has no row.
func TestCacheLossesNoLossSF45(t *testing.T) {
	if got := CacheLosses(waitInput(), 5*time.Minute, bigPrices()); len(got) != 0 {
		t.Errorf("CacheLosses = %+v; want none without a wait", got)
	}
}

// TestSumCacheLossesSF45: see SCENARIOS SF-45. The sum counts runs, lost waits by kind and the estimate; a run
// without a price is counted unpriced and leaves the estimate a lower bound.
func TestSumCacheLossesSF45(t *testing.T) {
	rows := []CacheLoss{
		{RunID: "a", Waits: 3, Lost: 2, LostKinds: []CacheWaitKind{WaitOwner, WaitCI}, USD: usd(1.5), WaitSeconds: 100},
		{RunID: "b", Waits: 1, Lost: 0, USD: usd(0), WaitSeconds: 20},
		{RunID: "c", Waits: 2, Lost: 1, LostKinds: []CacheWaitKind{WaitOwner}, WaitSeconds: 400},
		{RunID: "d", Waits: 1, Lost: 1, LostKinds: []CacheWaitKind{WaitBackoff}, USD: usd(0.25), WaitSeconds: 30},
	}
	want := CacheLossSum{RunsWithWaits: 4, RunsLost: 3, Waits: 7, Lost: 4, WaitSeconds: 550,
		ByKind: map[CacheWaitKind]int{WaitOwner: 2, WaitCI: 1, WaitBackoff: 1}, USD: 1.75, Unpriced: 1}
	if diff := cmp.Diff(want, SumCacheLosses(rows)); diff != "" {
		t.Errorf("sum (-want +got):\n%s", diff)
	}
	if got := SumCacheLosses(nil); got.RunsWithWaits != 0 || got.ByKind != nil {
		t.Errorf("sum of nothing = %+v; want zero", got)
	}
}

// TestCacheLossesWakeSF45: see SCENARIOS SF-45. A gating stretch counts only when it wakes the same session: one that
// ends in a merge or in a handover to a fresh run calls no idle session and counts nothing.
func TestCacheLossesWakeSF45(t *testing.T) {
	tests := []struct {
		name     string
		end      []Event
		wantRows int
	}{
		{"back to work on the same run", []Event{state(30, TaskGating, TaskRunning)}, 1},
		{"merged", []Event{merged(30), state(30, TaskGating, TaskDone)}, 0},
		{"handed over to a fresh run", []Event{runState(30, run1, RunReported, RunRolledOver),
			state(30, TaskGating, TaskRunning), started(31, run2)}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := waitInput(append([]Event{state(10, TaskRunning, TaskGating)}, tt.end...)...)
			got := CacheLosses(in, 5*time.Minute, bigPrices())
			if len(got) != tt.wantRows {
				t.Fatalf("CacheLosses = %+v; want %d rows", got, tt.wantRows)
			}
			if tt.wantRows == 1 && (got[0].Lost != 1 || got[0].LostKinds[0] != WaitCI) {
				t.Errorf("row = %+v; want one lost ci wait", got[0])
			}
		})
	}
}
