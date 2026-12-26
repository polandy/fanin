package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// unmergedGo is the go_ended reason of an early go whose merge ended without merging.
const unmergedGo = "it was given before the head was ready for the go, and its merge ended without merging"

// noopSync makes a1's head lack the base until the first branch update, which leaves the PR on its head.
type noopSync struct{ *movingBase }

func (b noopSync) UpdateBranch(ctx context.Context, p config.Project, pr int, head string) (string, error) {
	id, err := b.movingBase.UpdateBranch(ctx, p, pr, head)
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.behind, head)
	return id, err
}

// waitsAnew waits until a1 is ready for the go or done and checks that only calls merge calls went out, that the early
// go ended and that a new go merges.
func (r *mergeRig) waitsAnew(calls int) {
	r.t.Helper()
	r.until(func() bool { return r.lastVerdict("a1").Ready || r.task("a1").State == model.TaskDone })
	r.quiet()
	r.noBackground()
	if got := r.log.all(); len(got) != calls {
		r.t.Fatalf("merges = %v, want %d before the new go", got, calls)
	}
	r.endedEarly(unmergedGo)
	r.approveGo()
	r.until(r.taskIn("a1", model.TaskDone))
	if got := r.log.all(); len(got) != calls+2 {
		r.t.Errorf("merges after the new go = %v, want one more merge and its hook", got)
	}
}

// see SCENARIOS MG-53
func TestEarlyGoEndsWithItsMerge(t *testing.T) {
	parallel(t)
	const headAway = "def456"
	// movedAway gives the early go for A while the PR already has the pending head B.
	movedAway := func(t *testing.T) *mergeRig {
		t.Helper()
		r := earlyGoRig(t, false)
		r.f.answer(headed(pendingPR(), headAway))
		r.approveGo()
		r.until(func() bool { return r.readHead("a1") == headAway })
		r.noBackground()
		r.noMerge()
		return r
	}
	t.Run("MG-53_a_head_that_leaves_and_comes_back_asks_again", func(t *testing.T) {
		r := movedAway(t)
		r.f.answer(greenPR())
		r.readAgain()
		r.waitsAnew(0)
	})
	t.Run("MG-53_a_restart_while_the_other_head_is_pending_asks_again_too", func(t *testing.T) {
		r := movedAway(t)
		r.stop()
		r.f.answer(greenPR())
		r.restartWith(func(*fakeRuntime) {})
		r.readAgain()
		r.waitsAnew(0)
	})
	t.Run("MG-53_a_branch_update_without_effect_asks_again", func(t *testing.T) {
		r := earlyGoRig(t, false)
		head := greenPR().HeadSHA
		base := &movingBase{f: r.f, behind: map[string]bool{head: true}}
		r.onLoop(func(context.Context) { r.s.d.BaseSync = noopSync{base} })
		r.f.answer(greenPR())
		r.approveGo()
		(&goRig{mergeRig: r}).step(func() bool {
			return r.lastVerdict("a1").Ready || r.task("a1").State == model.TaskDone
		})
		r.waitsAnew(0)
		if diff := cmp.Diff([]string{head}, base.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-53_a_merge_a_restart_cut_off_under_a_rate_limit_asks_again", func(t *testing.T) {
		r := earlyGoRig(t, false)
		m := &blockingMerger{log: r.log, f: r.f, after: greenPR(), in: make(chan struct{}, 1)}
		r.merger = m
		r.onLoop(func(context.Context) { r.s.d.Merger = m })
		gates := &fakeGates{forge: r.f, kind: forge.KindGitHub}
		r.f.answer(greenPR())
		r.approveGo()
		r.await(m.in)
		r.stop()
		gates.err = limited(resetIn)
		r.gates = gates
		r.restartWith(func(*fakeRuntime) {})
		r.until(func() bool { return r.timers("a1")[gate.TimerRetry].Equal(resetDue) })
		r.noBackground()
		r.onLoop(func(context.Context) { gates.err = nil })
		r.advance(resetDue.Sub(r.clk.Now()))
		r.waitsAnew(1)
		if diff := cmp.Diff([]string{greenPR().HeadSHA, greenPR().HeadSHA}, m.boundHeads()); diff != "" {
			t.Errorf("merge calls, want the cut-off one and the one of the new go (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-53
func TestAnUnreadableGoNeverStands(t *testing.T) {
	parallel(t)
	g := newGoRig(t).asked()
	j := mergeJob{p: g.alpha(), run: g.run(RunID("a1", 1)), pr: prNumber, goHead: goH0}
	for name, end := range map[string]func(context.Context) error{
		"moved_head":  func(ctx context.Context) error { return g.s.headMoved(ctx, j, mergeEnd{moved: true, own: true}) },
		"branch_sync": func(ctx context.Context) error { return g.s.syncPending(ctx, j, mergeEnd{sync: &ownSync{head: goH0}}) },
	} {
		t.Run("MG-53_an_unreadable_store_is_an_error_and_keeps_no_go_for_the_next_green/"+name, func(t *testing.T) {
			g.onLoop(func(ctx context.Context) {
				dead, cancel := context.WithCancel(ctx)
				cancel()
				g.s.goHead["a1"] = goH0
				if err := end(dead); err == nil || !strings.Contains(err.Error(), "what the go of a1 covers") {
					t.Errorf("end of the merge = %v, want the unread go", err)
				}
				if g.s.goAgain["a1"] {
					t.Error("the unread go stands for the next green")
				}
				delete(g.s.goHead, "a1")
			})
		})
	}
}
