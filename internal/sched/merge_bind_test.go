package sched

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// dropReadyHead clears the persisted ready head of task id, as a task from before MG-20 has none.
func (r *mergeRig) dropReadyHead(id model.TaskID) {
	r.t.Helper()
	loops, err := r.st.LoopStates(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, l := range loops {
		if l.TaskID == id {
			l.ReadyHead = ""
			r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetLoopState(ctx, l) })
			return
		}
	}
	r.t.Fatalf("no loop state of task %s", id)
}

func TestMergeBinding(t *testing.T) {
	t.Run("MG-20_a_merge_without_go_head_or_re-gate_is_bound_to_the_verdict_head", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, r.m.boundHeads()); diff != "" {
			t.Errorf("bound heads (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-20_MG-1_an_analysis_go_is_bound_to_the_verdict_head_without_a_re-gate", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.ready("a1", prNumber)
		reads := r.f.prReads()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, r.m.boundHeads()); diff != "" {
			t.Errorf("bound heads (-want +got):\n%s", diff)
		}
		if got := r.f.prReads(); got != reads {
			t.Errorf("PR reads = %d, want %d: no re-gate", got, reads)
		}
	})

	t.Run("MG-20_a_push_between_the_verdict_and_the_merge_refuses_it_and_gates_the_new_head", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.m.first = fmt.Errorf("%w: head branch was modified", forge.ErrHeadMoved)
		r.m.during = func() { r.f.answer(movedPR()) }
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{greenPR().HeadSHA, movedHead}, r.m.boundHeads()); diff != "" {
			t.Errorf("bound heads (-want +got):\n%s", diff)
		}
		if v := r.events("a1", model.EventGateVerdict); len(v) != 2 {
			t.Errorf("verdicts = %q, want one for each head", v)
		}
	})

	t.Run("MG-20_an_empty_ready_head_re-gates_and_merges_nothing", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.ready("a1", prNumber)
		r.quiet()
		r.stop()
		r.dropReadyHead("a1")
		r.restartWith(func(*fakeRuntime) {})
		r.quiet()
		r.f.answer(redPR())
		r.goMerge("a1")
		r.until(func() bool { return strings.HasPrefix(r.lastDetail("a1"), RegateDetail) })
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, RegateDetail+"#42 RED") {
			t.Errorf("task detail = %q, want %s#42 RED", got, RegateDetail)
		}
		if got := r.f.prReads(); got != 1 {
			t.Errorf("PR reads = %d, want 1: the re-gate", got)
		}
		if got := r.m.boundHeads(); len(got) != 0 {
			t.Errorf("merge calls = %q, want none", got)
		}
	})

	t.Run("MG-20_SP-18_a_restart_between_verdict_and_go_binds_the_persisted_ready_head", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.ready("a1", prNumber)
		r.quiet()
		r.restart()
		r.quiet()
		reads := r.f.prReads()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, r.m.boundHeads()); diff != "" {
			t.Errorf("bound heads (-want +got):\n%s", diff)
		}
		if got := r.f.prReads(); got != reads {
			t.Errorf("PR reads = %d, want %d: the persisted head binds without a re-gate", got, reads)
		}
	})
}
