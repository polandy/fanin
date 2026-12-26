package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// crashRestarts bounds the restarts of one replay; a crash replay restarts once, as the fault ends with it.
const crashRestarts = 3

// The write hook's ops the crash tests key on.
const (
	opTakeLease   = "TakeLease"
	opReleaseLock = "ReleaseLock"
	opSaveCursors = "SaveEventCursors"
)

// crashMergeRig is a merge rig on a hooked store whose forge reports PR 42 merged once the merger merged it.
func crashMergeRig(t *testing.T, inject func(int, string) error) (*mergeRig, *faultState) {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	r.m.during = func() {
		r.f.mu.Lock()
		defer r.f.mu.Unlock()
		for i := range r.f.prs {
			r.f.prs[i].State = forge.StateMerged
		}
	}
	f := newFaultState(inject)
	r.faults, r.storeOpts = f, []store.Option{store.WithWriteHook(f.hook)}
	r.reopen()
	return r, f
}

// mergeThroughCrash readies a1's PR 42 and gives the go, which is write 1; inject numbers the writes from there.
// The loop runs, restarting after a crash, until a1 is done or waits on the owner and the loop is quiet; without a
// fault a1 must be done, as the hold of the running hook is not a settled state.
func mergeThroughCrash(t *testing.T, inject func(int, string) error) (*mergeRig, *faultState) {
	t.Helper()
	r, f := crashMergeRig(t, inject)
	r.start()
	r.ready("a1", prNumber)
	r.quiet()
	f.arm()
	r.goMerge("a1")
	settled := r.mergeSettled("a1")
	if inject == nil {
		settled = r.taskIn("a1", model.TaskDone)
	}
	for range crashRestarts {
		if !r.guard(func() {
			r.until(settled)
			r.quiet()
		}, func(*fakeRuntime) {}) {
			return r, f
		}
	}
	t.Fatalf("a1 did not settle within %d restarts", crashRestarts)
	return r, f
}

// crashAtOp crashes the store at the j-th write of op and at every write after it; unlike storetest.CrashAt it does
// not depend on how many passes of the loop saved their cursors before.
func crashAtOp(op string, j int) func(int, string) error {
	var mu sync.Mutex
	seen, down := 0, false
	return func(n int, got string) error {
		mu.Lock()
		defer mu.Unlock()
		if got == op {
			seen++
			down = down || seen == j
		}
		if down {
			return fmt.Errorf("crash at write %d of %s (write %d): %w", j, op, n, storetest.ErrCrash)
		}
		return nil
	}
}

// mergeSettled holds once task id is done or waits on the owner with a question or a hold the hook's run does not own.
func (r *mergeRig) mergeSettled(id model.TaskID) func() bool {
	return func() bool {
		if r.task(id).State == model.TaskDone {
			return true
		}
		qs, err := r.st.OpenQuestions(r.t.Context())
		if err != nil {
			r.t.Fatal(err)
		}
		for _, q := range qs {
			if q.TaskID == id {
				return true
			}
		}
		return slices.ContainsFunc(r.holds(), func(h model.Hold) bool { return h.Reason != hook.RunningReason(prNumber) })
	}
}

// mergeLogCount counts the lines of the merge log that start with prefix.
func (r *mergeRig) mergeLogCount(prefix string) int {
	n := 0
	for _, line := range r.log.all() {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

// see SCENARIOS RP-13, RP-14
func TestCrashMerge(t *testing.T) {
	rec, f := mergeThroughCrash(t, nil)
	if got := rec.task("a1").State; got != model.TaskDone {
		t.Fatalf("a1 without a crash = %s, want %s", got, model.TaskDone)
	}
	writes := f.writes()
	if !slices.ContainsFunc(writes, func(op string) bool { return strings.Contains(op, string(model.EventHookFinished)) }) {
		t.Fatalf("writes after the go = %v, want one that records the hook's end", writes)
	}
	last := slices.Index(writes, opReleaseLock)
	if last < 0 {
		t.Fatalf("writes after the go = %v, want one that releases the merge lock", writes)
	}
	// the cursor saves race the loop's passes; the random driver covers them
	seen := map[string]int{}
	for k, op := range writes[:last+1] {
		if op == opSaveCursors {
			continue
		}
		seen[op]++
		if k == 0 {
			continue
		}
		j := seen[op]
		t.Run(fmt.Sprintf("RP-13_RP-14_crash_at_%s_%d", op, j), func(t *testing.T) {
			r, f := mergeThroughCrash(t, crashAtOp(op, j))
			if f.firedAt() == "" {
				t.Fatalf("no crash at write %d of %s in %v", j, op, f.writes())
			}
			if got := r.mergeLogCount("merge #"); got != 1 {
				t.Errorf("merge calls = %d (%v), want 1", got, r.log.all())
			}
			if got := r.mergeLogCount("hook #"); got > 1 {
				t.Errorf("hook runs = %d (%v), want at most 1", got, r.log.all())
			}
		})
	}
}

// see SCENARIOS RP-15
func TestRetryReconciles(t *testing.T) {
	parallel(t)
	t.Run("RP-15_a_gate_read_lost_to_a_failed_write_starts_again_at_the_retry", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		var failed atomic.Bool
		f := newFaultState(func(_ int, op string) error {
			if op == opTakeLease && !failed.Swap(true) {
				return errInjectedWrite
			}
			return nil
		})
		r.storeOpts = []store.Option{store.WithWriteHook(f.hook)}
		r.reopen()
		r.start()
		run := r.startAnalysis("a1")
		f.arm()
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		r.until(r.logged("take the gate_read lease"))
		r.until(r.taskIn("a1", model.TaskGating))
		r.clk.Advance(RetryAfter)
		r.quiet()
		if got := r.events("a1", model.EventReconciled); !slices.Contains(got, ReconcileNoGate) {
			t.Fatalf("reconciled at the retry = %v, want %q", got, ReconcileNoGate)
		}
		r.until(r.hasEvent("a1", model.EventGateVerdict))
	})
}

// see SCENARIOS RP-13
func TestMergeSettledIgnoresRunningHook(t *testing.T) {
	r := newMergeRig(t, mergeConfig())
	r.start()
	r.ready("a1", prNumber)
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: hook.RunningReason(prNumber)})
		return err
	})
	if r.mergeSettled("a1")() {
		t.Fatal("a running post-merge hook's hold settled a1, want it to wait for the hook's end")
	}
}
