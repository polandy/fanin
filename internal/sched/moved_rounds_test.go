package sched

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

func TestMovedRounds(t *testing.T) {
	parallel(t)
	t.Run("MG-36_a_head_that_keeps_moving_gates_each_new_head_and_then_asks_the_owner", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, codeFile)
		r.m.err = fmt.Errorf("%w: expected head sha didn't match current head ref (HTTP 422)", forge.ErrHeadMoved)
		r.m.during = func() { r.f.answer(movedPR()) }
		r.start()
		r.readyPR()
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		want := []string{greenPR().HeadSHA, movedHead, movedHead}
		if diff := cmp.Diff(want, r.m.boundHeads()); diff != "" {
			t.Errorf("merge calls (-want +got):\n%s", diff)
		}
		if got := len(r.events("a1", model.EventGateVerdict)); got != 3 {
			t.Errorf("gate verdicts = %d, want one for each of the 3 rounds", got)
		}
		if got := r.lastDetail("a1"); !strings.Contains(got, "moved in 3 consecutive") {
			t.Errorf("task detail = %q, want the moved-head question", got)
		}
		if got := r.m.unbound; len(got) != 0 {
			t.Errorf("merges on a stale verdict = %q, want none", got)
		}
	})
}

// seqBranches answers OnlyMerges from a list: true is a base merge, false a worker push.
type seqBranches struct {
	fakeBranchWork
	seq []bool
	n   int
}

func (b *seqBranches) OnlyMerges(_ context.Context, _ config.Project, _, _, _ string) (bool, error) {
	offLoop("BaseMerges.OnlyMerges")
	only := b.seq[min(b.n, len(b.seq)-1)]
	b.n++
	return only, nil
}

// movingRig is a PR whose merge the forge refuses as moved on every attempt, each time showing a new head.
func movingRig(t *testing.T, b BranchWork) *mergeRig {
	t.Helper()
	r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, codeFile)
	r.branches = b
	r.m.err = fmt.Errorf("%w: expected head sha didn't match current head ref (HTTP 422)", forge.ErrHeadMoved)
	moves := 0
	r.m.during = func() {
		moves++
		pr := movedPR()
		pr.HeadSHA = fmt.Sprintf("head%d", moves)
		r.f.answer(pr)
	}
	r.start()
	r.readyPR()
	return r
}

func TestMovedRoundsOwnSync(t *testing.T) {
	parallel(t)
	t.Run("MG-37_three_own_base_syncs_in_a_row_ask_no_owner", func(t *testing.T) {
		r := movingRig(t, &seqBranches{seq: []bool{true}})
		r.verdicts(5)
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s after 5 own syncs, want no owner question", got)
		}
	})
	t.Run("MG-37_two_own_syncs_and_a_worker_push_count_one", func(t *testing.T) {
		// own, own, worker, then own syncs only: the count stays 1 of 3.
		r := movingRig(t, &seqBranches{seq: []bool{true, true, false, true}})
		r.verdicts(5)
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s, want no owner question at 1 worker move", got)
		}
	})
	t.Run("MG-37_worker_pushes_still_ask_the_owner_after_the_limit", func(t *testing.T) {
		r := movingRig(t, &seqBranches{seq: []bool{true, true, false, false, false}})
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := len(r.events("a1", model.EventGateVerdict)); got != 5 {
			t.Errorf("gate verdicts = %d, want 5: 2 own syncs, then 3 worker rounds", got)
		}
	})
	t.Run("MG-37_a_base_sync_by_fanind_is_never_counted", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Merge.MovedRounds = 1
		r := prRig(t, cfg)
		r.branches = &mergeOnlyBranches{only: true}
		bs := &fakeBaseSync{behind: map[string]int{greenPR().HeadSHA: 2}, f: r.f}
		r.baseSync = bs
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

func TestMovedRoundsNoopSync(t *testing.T) {
	parallel(t)
	t.Run("MG-37_an_update_that_leaves_the_head_unchanged_counts_and_asks_the_owner", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Merge.MovedRounds = 2
		r := prRig(t, cfg)
		r.branches = &mergeOnlyBranches{only: true}
		bs := &fakeBaseSync{behind: map[string]int{greenPR().HeadSHA: 2}, f: r.f, noop: true}
		r.baseSync = bs
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		start := r.clk.Now()
		r.untilSynced(model.TaskNeedsOwner)
		if got := len(bs.updated()); got != 2 {
			t.Errorf("branch updates = %d, want 2 before the owner is asked", got)
		}
		if got := r.clk.Now().Sub(start); got < 2*SyncGrace {
			t.Errorf("owner asked after %s, want both updates to wait out the grace of %s", got, SyncGrace)
		}
	})
}
