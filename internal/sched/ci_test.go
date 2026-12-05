package sched

import (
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
		for i := range got {
			got[i].ID = 0
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("ci_runs (-want +got):\n%s", diff)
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
}
