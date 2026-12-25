package sched

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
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
			l.ReadyHead, l.AskedHead = "", ""
			r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetLoopState(ctx, l) })
			return
		}
	}
	r.t.Fatalf("no loop state of task %s", id)
}

func TestMergeBinding(t *testing.T) {
	parallel(t)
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

	t.Run("MG-20_GT-8_checks_that_start_between_the_re-gate_reads_of_a_NOCI_PR_merge_nothing", func(t *testing.T) {
		r := nociReady(t)
		r.f.answer(noChecksPR(), pendingPR())
		r.goMerge("a1")
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerPoll]; return ok })
		if got := r.f.prReads(); got < 2 {
			t.Errorf("PR reads = %d, want the re-gate and its head read", got)
		}
		if got := r.m.boundHeads(); len(got) != 0 {
			t.Errorf("merge calls = %q, want none", got)
		}
	})

	t.Run("MG-20_GT-8_an_unreadable_head_of_a_NOCI_PR_asks_the_owner_and_merges_nothing", func(t *testing.T) {
		r := nociReady(t)
		r.f.answer(noChecksPR())
		r.f.mu.Lock()
		r.f.prs, r.f.errs = []forge.PR{noChecksPR(), {}}, []error{nil, forge.ErrNetwork}
		r.f.mu.Unlock()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, "re-gate unreadable") {
			t.Errorf("task detail = %q, want re-gate unreadable", got)
		}
		if got := r.m.boundHeads(); len(got) != 0 {
			t.Errorf("merge calls = %q, want none", got)
		}
	})
}

// unchecked is a PR whose green head moved to headSecond, which has no checks, while its merge starts.
func unchecked(t *testing.T, lockWait bool, res model.Result) *mergeRig {
	t.Helper()
	r := giteaPushRig(t, newGiteaOpener(t, http.StatusOK, nil, []string{firstCommit}))
	r.cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute), NociAfterPolls: 1,
		MaxPolls: 2}
	r.m.greenHeads = func(int) []string { return []string{headSecond} } // the head the owner's go names
	bare := headed(noChecksPR(), headSecond)
	if !lockWait {
		r.f.answer(greenPR(), bare)
	}
	r.start()
	run := r.startPR("a1", "")
	if lockWait {
		r.ghostLock()
	}
	r.report(run, res)
	if lockWait {
		r.await(r.waits)
		r.f.answer(bare)
		r.releaseGhost()
	}
	return r
}

// see SCENARIOS MG-40, GT-8
func TestRegateWithoutChecks(t *testing.T) {
	parallel(t)
	pushed := model.Result{Kind: model.ResultPushed, Branch: headBranch}
	for _, c := range []struct {
		name string
		wait bool
		res  model.Result
	}{
		{"a_pushed_PR", false, pushed},
		{"a_pushed_PR_that_waited_for_the_lock", true, pushed},
		{"a_done_pr_that_waited_for_the_lock", true, donePR},
	} {
		t.Run("MG-40_GT-8_"+c.name+"_merges_a_head_without_checks_only_on_the_owner_go", func(t *testing.T) {
			r := unchecked(t, c.wait, c.res)
			ended := func() bool {
				return r.task("a1").State != model.TaskGating && r.hasEvent("a1", model.EventGateVerdict)()
			}
			r.until(func() bool { _, ok := r.timers("a1")[gate.TimerPoll]; return ok || ended() })
			if r.noMerge(); ended() {
				t.Fatalf("a1 = %s before any go, want %s", r.task("a1").State, model.TaskGating)
			}
			r.advance(time.Minute)
			r.until(func() bool { return r.lastVerdict("a1").Ready })
			r.noBackground()
			r.quiet()
			r.noMerge()
			if v := r.lastVerdict("a1"); v.Head != headSecond || !strings.Contains(v.Summary, NoCINote) {
				t.Errorf("verdict = %+v, want NOCI ready for %s", v, headSecond)
			}
			r.goMerge("a1")
			r.until(r.taskIn("a1", model.TaskDone))
			if diff := cmp.Diff([]string{headSecond}, r.m.boundHeads()); diff != "" {
				t.Errorf("bound heads (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("MG-20_GT-8_a_go_for_a_NOCI_head_never_merges_another_head_without_checks", func(t *testing.T) {
		r := nociReady(t)
		r.f.answer(headed(noChecksPR(), headSecond))
		r.goMerge("a1")
		r.until(func() bool {
			_, ok := r.timers("a1")[gate.TimerPoll]
			return ok || r.task("a1").State != model.TaskGating
		})
		r.noMerge()
	})

	t.Run("MG-40_a_docs_PR_that_turned_to_code_during_a_pending_re-gate_waits_for_the_go", func(t *testing.T) {
		r := giteaPushRig(t, newGiteaOpener(t, http.StatusOK, nil, []string{firstCommit}))
		r.cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute), NociAfterPolls: 5, MaxPolls: 40}
		r.start()
		run := r.startPR("a1", "")
		r.ghostLock()
		r.report(run, pushed)
		r.await(r.waits)
		r.f.answer(headed(pendingPR(), headSecond))
		r.releaseGhost()
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerPoll]; return ok })
		r.noBackground()
		r.f.mu.Lock()
		r.f.files = []string{codeFile}
		r.f.mu.Unlock()
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(time.Minute)
		r.until(func() bool { return r.lastVerdict("a1").Ready || r.taskIn("a1", model.TaskDone)() })
		r.noBackground()
		r.quiet()
		r.noMerge()
	})
}

// nociReady is a merge rig whose Gitea PR without CI got its NOCI ready verdict.
func nociReady(t *testing.T) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute), NociAfterPolls: 1,
		MaxPolls: 2}
	r := prRig(t, cfg, noChecksPR())
	r.gates = &fakeGates{forge: r.f, kind: forge.KindGitea}
	r.start()
	r.report(r.startPR("a1", ""), donePR)
	for !r.hasEvent("a1", model.EventGateVerdict)() {
		r.until(func() bool {
			_, ok := r.timers("a1")[gate.TimerPoll]
			return ok || r.hasEvent("a1", model.EventGateVerdict)()
		})
		r.advance(time.Minute)
	}
	r.quiet()
	r.noBackground()
	return r
}
