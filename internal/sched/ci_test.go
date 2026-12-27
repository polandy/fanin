package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

func (h *harness) ciRuns() []model.CIRun {
	h.t.Helper()
	runs, err := h.st.CIRuns(h.t.Context(), "alpha")
	if err != nil {
		h.t.Fatal(err)
	}
	return runs
}

func TestCIRunsFromGate(t *testing.T) {
	parallel(t)
	t.Run("CI-1_a_red_gate_stores_the_completed_checks_without_the_review_status", func(t *testing.T) {
		pr := redPR()
		pr.Checks[0].StartedAt = pr.Checks[0].UpdatedAt.Add(-3 * time.Minute)
		pr.Checks = append(pr.Checks,
			forge.Check{Name: "slow", State: forge.CheckPending, UpdatedAt: epoch},
			forge.Check{Name: "skipped", State: forge.CheckSkipped, UpdatedAt: epoch},
			forge.Check{Name: "expected", State: forge.CheckPending, Expected: true})
		r := prRig(t, mergeConfig(), pr)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		want := []model.CIRun{{Project: "alpha", TaskID: "a1", PR: prNumber, Head: "abc123", Check: "ci",
			Conclusion: model.CIConclusionFailure, Reason: model.CIReasonOther, Branch: model.CIBranchPR,
			StartedAt: pr.Checks[0].StartedAt, FinishedAt: epoch, Duration: 3 * time.Minute}}
		got := r.ciRuns()
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("ci_runs (-want +got):\n%s", diff)
		}
	})

	t.Run("CI-1_a_second_gate_read_of_the_same_run_stores_nothing_more", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.redRound(run, 2)
		got := r.ciRuns()
		if len(got) != 1 {
			t.Errorf("CI-1: ci_runs after two reads = %+v, want one row", got)
		}
	})

	t.Run("CI-1_a_forge_read_that_fails_stores_nothing", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR())
		r.f.prs = nil
		r.f.errs = []error{forge.ErrNetwork}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.quiet()
		if got := r.ciRuns(); len(got) != 0 {
			t.Errorf("ci_runs = %+v, want none after an unreadable gate (%v)", got, gate.ErrUnreadable)
		}
	})

	t.Run("CI-5_a_store_write_that_fails_is_logged_and_the_verdict_stands", func(t *testing.T) {
		pr := redPR()
		pr.Checks = append(pr.Checks, forge.Check{State: forge.CheckSuccess, UpdatedAt: epoch})
		r := prRig(t, mergeConfig(), pr)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		if got := r.ciRuns(); len(got) != 0 {
			t.Errorf("ci_runs = %+v, want none after a failed write", got)
		}
		if logs := r.logs.String(); !strings.Contains(logs, "sched: CI runs not stored") {
			t.Errorf("log lacks the CI write failure:\n%s", logs)
		}
	})
}

// wantNote fails unless exactly one note sent starts with prefix and ends with suffix.
func (r *mergeRig) wantNote(prefix, suffix string) {
	r.t.Helper()
	sent := r.nt.sent()
	n := 0
	for _, note := range sent {
		if strings.HasPrefix(note.Text, prefix) && strings.HasSuffix(note.Text, suffix) {
			n++
		}
	}
	if n != 1 {
		r.t.Errorf("notes = %+v, want one %q…%q", sent, prefix, suffix)
	}
}

func TestCIHoldNotes(t *testing.T) {
	parallel(t)
	t.Run("UT-19_the_unreadable_re-read_note_says_merge_stop", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.ciFixes = &fakeCIFixes{err: errBaseCI}
		r.start()
		h := r.queuedFixHoldPR(prNumber)
		r.advance(CIHoldRecheck)
		r.until(r.loggedN(CIUnreadLog, 1))
		r.noBackground()
		r.wantNote("merge stop "+h.ID+" of ci: the CI of main is unreadable: ",
			"; the merge stop stays until a read succeeds or 'fanin hold lift "+h.ID+"'")
	})
	t.Run("UT-19_the_cancelled_fix_note_says_merge_stop", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		h := r.holds()[0]
		r.until(r.runIn(RunID(h.FixTask, 1), model.RunWorking))
		if err := r.owner().Cancel(t.Context(), h.FixTask, "", "not now"); err != nil {
			t.Fatal(err)
		}
		r.until(r.loggedN(CIFixCancelledLog, 1))
		r.noBackground()
		r.wantNote(string(h.FixTask)+" is cancelled; the merge stop "+h.ID+" (ci) still stands: "+h.Reason+"; ",
			"'fanin hold lift "+h.ID+"' lifts it")
	})
}
