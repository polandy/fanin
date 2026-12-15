package sched

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// silentRig is the harness on cfg with owner task a1 started and idle for idleFor.
func silentRig(cfg func() config.Config, idleFor time.Duration) faultRig {
	return func(t *testing.T) (*harness, func() model.Run) {
		h := newHarness(t, cfg())
		return h, func() model.Run {
			run := h.startOwner("a1")
			h.send(run.Worker.Agent, idle())
			h.advance(idleFor)
			return run
		}
	}
}

// lastRunConfig is testConfig with one run per task: a timeout fails the task.
func lastRunConfig() config.Config {
	cfg := testConfig()
	cfg.Projects[0].Budgets.MaxRunsPerTask = 1
	return cfg
}

// timerCases is the number of timer cases per fault kind; the flat case index is i*timerCases+j.
const timerCases = 4

// see SCENARIOS WD-8
func TestTimerFaultSweep(t *testing.T) {
	parallel(t)
	for i, c := range []struct {
		name string
		opt  func(*storeFault) store.Option
	}{
		{faultRead, func(f *storeFault) store.Option { return store.WithReadHook(f.read) }},
		{faultWrite, func(f *storeFault) store.Option { return store.WithWriteHook(f.write) }},
	} {
		for j, tc := range []struct {
			name string
			rig  faultRig
			wait time.Duration
		}{
			{"stall_nudge", silentRig(testConfig, 0), stallAfter},
			{"timeout_handover", silentRig(testConfig, stallAfter), workerTimeout - stallAfter},
			{"last_run_timeout", silentRig(lastRunConfig, stallAfter), workerTimeout - stallAfter},
			{"wall_handover", silentRig(wallConfig, 0), wallMax},
		} {
			if racedOut(i*timerCases + j) {
				continue
			}
			act := func(h *harness, _ model.Run) { h.advance(tc.wait) }
			t.Run("WD-8_each_"+c.name+"_of_a_"+tc.name+"_is_retried", func(t *testing.T) {
				base := actUnder(t, tc.rig, c.opt, act, 0, "")
				want, total := base.state, base.calls
				if total == 0 {
					t.Fatal("the timer made no store call")
				}
				for at := int64(1); at <= total; at += faultStride(total) {
					if got := actUnder(t, tc.rig, c.opt, act, at, want).state; got != want {
						t.Errorf("fault at store call %d of %d: task ends %s, want %s as without a fault", at, total, got, want)
					}
				}
			})
		}
	}
}
