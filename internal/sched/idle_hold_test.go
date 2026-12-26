package sched

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// heldLane is a rig whose ci hold names the working fix task f1 and whose one lane slot f1 holds, so the expedited
// lane task b1 stays ready past the hold.
func heldLane(t *testing.T, opts ...store.Option) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].FixLaneSlots = 1
	r := newMergeRig(t, cfg)
	r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
	if len(opts) > 0 {
		r.storeOpts = opts
		r.reopen()
	}
	r.laneTask("f1")
	r.holdOnFix()
	r.addTask(ownerTask("b1"))
	r.expedite("b1")
	return r
}

// see SCENARIOS SQ-51
func TestStepWithoutChangeParks(t *testing.T) {
	parallel(t)
	t.Run("SQ-51_a_ready_expedited_task_under_a_ci_hold_lets_the_loop_park", func(t *testing.T) {
		var wc *storetest.WriteCount
		r := heldLane(t, store.WithWriteHook(func(n int, op string) error {
			if wc == nil {
				return nil
			}
			return wc.Hook(n, op)
		}))
		wc = storetest.NewWriteCount(t, r.path)
		r.start()
		r.until(r.runIn(RunID("f1", 1), model.RunWorking))
		r.noBackground()
		if runs := r.runs("b1"); len(runs) != 0 {
			t.Fatalf("runs of b1 = %+v, want it ready behind f1's lane slot", runs)
		}
		if got := r.events("b1", model.EventHoldPassed); len(got) != 1 {
			t.Errorf("hold_passed events of b1 = %q, want one", got)
		}
		wc.Mark(t, r.st)
		waits, writes := r.harness.waits.Load(), r.st.WriteCount()
		r.onLoop(func(context.Context) {})
		if got := r.harness.waits.Load() - waits; got != 1 || !r.parks.Load() {
			t.Errorf("one post made %d steps, parked = %v; want 1 step and a parked loop", got, r.parks.Load())
		}
		if got := r.st.WriteCount() - writes; got != 0 {
			t.Errorf("the idle step counted %d writes, want 0", got)
		}
		if got := wc.Since(t); !got.Empty() {
			t.Errorf("the idle step wrote %s, want no transaction", got)
		}
		waits = r.harness.waits.Load()
		r.quiet()
		// The step publishes its cursor before it counts its wait, so the count is waited for (SQ-51).
		r.until(func() bool { return r.harness.waits.Load() > waits })
	})
}

// see SCENARIOS SQ-51
func TestNotePassedUnreadable(t *testing.T) {
	parallel(t)
	t.Run("SQ-51_an_unreadable_hold_passed_is_an_error_and_writes_nothing", func(t *testing.T) {
		boom := errors.New("boom")
		var broken atomic.Bool
		r := heldLane(t, store.WithReadHook(func(q string) error {
			if broken.Load() && strings.Contains(q, "FROM events") {
				return boom
			}
			return nil
		}))
		r.addTask(ownerTask("c1"))
		r.start()
		r.until(r.runIn(RunID("f1", 1), model.RunWorking))
		r.noBackground()
		writes := r.st.WriteCount()
		var err error
		r.onLoop(func(ctx context.Context) {
			broken.Store(true)
			defer broken.Store(false)
			err = r.s.notePassed(ctx, r.alpha(), "c1", model.Hold{ID: "h1", Kind: model.HoldCI})
		})
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "task c1 passing hold h1") {
			t.Errorf("notePassed = %v, want the failed read naming the task and the hold", err)
		}
		if got := r.st.WriteCount() - writes; got != 0 {
			t.Errorf("notePassed counted %d writes, want 0", got)
		}
		if got := r.events("c1", model.EventHoldPassed); len(got) != 0 {
			t.Errorf("hold_passed events of c1 = %q, want none", got)
		}
	})
}
