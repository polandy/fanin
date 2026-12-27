package gate_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS GH-120
// TestGH120Reading reads the PR through the gate and checks the reading and the phase it gives.
func TestGH120Reading(t *testing.T) {
	skipped, fanin := check(chkE2E, forge.CheckSkipped, 2), check(gate.FullContext, forge.CheckPending, 3)
	render := check(chkRender, forge.CheckSuccess, 2)
	reading := func(set func(r *model.GateReading)) model.GateReading {
		r := model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseUpToDate, CI: model.GateCIGreen,
			Green: 2, Total: 2, FullMissing: []string{chkE2E}, Review: model.GateReviewReady}
		set(&r)
		return r
	}
	for _, tc := range []struct {
		name  string
		pr    forge.PR
		want  model.GateReading
		phase model.GatePhase
	}{
		{"quick_green", quickPR(skipped, render, fanin), reading(func(*model.GateReading) {}), model.GatePhaseCI},
		{"full_check_runs", quickPR(check(chkE2E, forge.CheckPending, 2), render), reading(func(*model.GateReading) {}),
			model.GatePhaseCI},
		{"quick_check_runs", quickPR(skipped, render, check(chkLint, forge.CheckPending, 2)),
			reading(func(r *model.GateReading) {
				r.CI, r.Total, r.Open, r.Running = model.GateCIRunning, 3, []string{chkLint}, 1
				r.CIStarted = check(chkLint, forge.CheckPending, 2).UpdatedAt
			}), model.GatePhaseCI},
		{"review_to_come", openPR(check(ciCheck, forge.CheckSuccess, 0), skipped, render),
			reading(func(r *model.GateReading) { r.Review = model.GateReviewNone }), model.GatePhaseReview},
		{"full_check_failed", quickPR(check(chkE2E, forge.CheckFailure, 2), render), reading(func(r *model.GateReading) {
			r.CI, r.Total, r.Failed = model.GateCIRed, 3, []string{chkE2E}
		}), model.GatePhaseFixing},
		{"all_green", quickPR(check(chkE2E, forge.CheckSuccess, 2), render), reading(func(r *model.GateReading) {
			r.Green, r.Total, r.FullMissing = 3, 3, nil
		}), model.GatePhaseMerging},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := gate.NewReading(tc.pr, mustRead(t, answer(tc.pr), fullTarget()), base, false, false)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("reading (-want +got):\n%s", diff)
			}
			if p := gate.ReadingPhase(got); p != tc.phase {
				t.Errorf("phase %s, want %s", p, tc.phase)
			}
		})
	}
}

// see SCENARIOS GH-120
// TestGH120WaitingStepNamesTheMissingCheck reads through the watcher, whose waiting step is all the daemon gets.
func TestGH120WaitingStepNamesTheMissingCheck(t *testing.T) {
	render := check(chkRender, forge.CheckSuccess, 2)
	for name, pr := range map[string]forge.PR{
		"skipped":    quickPR(check(chkE2E, forge.CheckSkipped, 2), render),
		"not_posted": quickPR(render),
		"pending":    quickPR(check(chkE2E, forge.CheckPending, 2), render),
	} {
		t.Run(name, func(t *testing.T) {
			w := gate.NewWatcher(answer(pr), clock.NewManual(start.Add(30*time.Minute)), limits(), "p", "t-1", fullTarget())
			step, err := w.Turn(context.Background(), &fakeTimers{}, gate.State{})
			if err != nil || step.Final {
				t.Fatalf("step %+v, %v, want a waiting step", step, err)
			}
			got := gate.NewReading(pr, step.Result, base, false, false)
			if diff := cmp.Diff([]string{chkE2E}, got.FullMissing); diff != "" {
				t.Errorf("FullMissing (-want +got):\n%s", diff)
			}
			if p := gate.ReadingPhase(got); p != model.GatePhaseCI || len(got.Open) != 0 {
				t.Errorf("phase %s with open %v, want %s and none open", p, got.Open, model.GatePhaseCI)
			}
			if step.Result.Verdict != "" {
				t.Errorf("waiting step has the verdict %s, want none", step.Result.Verdict)
			}
		})
	}
}

// see SCENARIOS GH-120
func TestGH120Sentences(t *testing.T) {
	for _, tc := range []struct {
		name     string
		set      func(f *gate.Facts)
		phase    model.GatePhase
		sentence string
		waitsOn  string
	}{
		{"quick_green", func(*gate.Facts) {}, model.GatePhaseCI,
			"Quick green on abc123d; e2e must still pass before it merges.", gate.WaitsOnCI},
		{"no_quick_check", func(f *gate.Facts) { f.Reading.CI, f.Reading.Total = model.GateCINone, 0 }, model.GatePhaseCI,
			"No quick check has run on abc123d; e2e must still pass before it merges.", gate.WaitsOnCI},
		{"quick_check_open", func(f *gate.Facts) {
			f.Reading.CI, f.Reading.Total, f.Reading.Open = model.GateCIRunning, 4, []string{chkLint}
		}, model.GatePhaseCI, "CI runs on abc123d: 3 of 4 green, lint still running.", gate.WaitsOnCI},
		{"review_runs", func(f *gate.Facts) { f.Reading.Review = model.GateReviewRuns }, model.GatePhaseReview,
			"Review runs on abc123d; the quick checks are green (3 of 3).", gate.WaitsOnReview},
		{"review_next", func(f *gate.Facts) { f.Reading.Review = model.GateReviewNone }, model.GatePhaseReview,
			"The quick checks are green on abc123d (3 of 3); the review starts next.", gate.WaitsOnReview},
		{"held", func(f *gate.Facts) { f.Held = "release hold" }, model.GatePhaseHeld,
			"Quick green on abc123d, but a hold stops the merge: release hold.", gate.WaitsOnHold},
		{"turn", func(f *gate.Facts) { f.Turn, f.Position, f.Ahead = model.GateTurnQueued, 2, "t-1" }, model.GatePhaseTurn,
			"Quick green on abc123d; place 2 in the merge line, t-1 merges first.", gate.WaitsOnTurn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mergingFacts()
			f.Reading.FullMissing = []string{chkE2E}
			tc.set(&f)
			v := gate.ViewOf(f)
			if v.Phase != tc.phase || v.Sentence != tc.sentence || v.WaitsOn != tc.waitsOn {
				t.Errorf("view = %s %q %s, want %s %q %s", v.Phase, v.Sentence, v.WaitsOn, tc.phase, tc.sentence, tc.waitsOn)
			}
		})
	}
}

// see SCENARIOS GH-120
func TestGH120ReadingWithAnotherMissingCheckIsNew(t *testing.T) {
	r := mergingFacts().Reading
	o := r
	o.FullMissing = []string{chkE2E}
	if r.SameAs(o) || !o.SameAs(o) {
		t.Errorf("SameAs = %t for another missing check, %t for the same", r.SameAs(o), o.SameAs(o))
	}
}
