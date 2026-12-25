package sched

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS WD-12
func TestLoopBeat(t *testing.T) {
	parallel(t)
	t.Run("WD-12_a_blocked_loop_stops_feeding_the_watchdog", func(t *testing.T) {
		var beats atomic.Int64
		h := newHarness(t, testConfig())
		h.beatFn = func() { beats.Add(1) }
		h.start()
		first := beats.Load()
		if first == 0 {
			t.Fatal("beats after the first step = 0, want a feed once the step is done")
		}
		entered, release := make(chan struct{}), make(chan struct{})
		go h.s.post(t.Context(), func(context.Context) {
			close(entered)
			<-release
		})
		<-entered
		h.clk.Advance(10 * ReconcileEvery)
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		if got := beats.Load(); got != first {
			t.Errorf("beats while the loop is blocked = %d, want %d: no step completes, so nothing feeds", got, first)
		}
		close(release)
		h.until(func() bool { return beats.Load() > first })
	})
}

// see SCENARIOS OB-11
func TestLoopStats(t *testing.T) {
	parallel(t)
	t.Run("OB-11_tasks_without_a_driver_are_counted_each_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		h.disarmTimers("a1", func(string) bool { return true })
		h.advance(ReconcileEvery)
		h.until(func() bool { return h.stats.NoDriver() == 1 })
		h.advance(ReconcileEvery)
		h.until(func() bool { return h.stats.NoDriver() == 0 })
	})

	t.Run("OB-11_the_oldest_gate_episode_starts_with_its_first_wait", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		r.start()
		if _, ok := r.stats.OldestGate(); ok {
			t.Fatal("gate episode before any gate, want none")
		}
		started := r.clk.Now()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.stats.OldestGate(); return ok })
		if at, _ := r.stats.OldestGate(); !at.Equal(started) {
			t.Errorf("oldest gate episode since %v, want %v", at, started)
		}
	})

	t.Run("OB-11_a_nudge_withheld_for_a_spent_budget_is_counted", func(t *testing.T) {
		r := prRig(t, mergeConfig(), reviewRedPR())
		r.start()
		run := r.startPR("a1", "")
		for i := 1; i <= ReviewNudges; i++ {
			r.reviewRound(run, i)
		}
		if got := r.stats.NudgesAvoided(); got != 0 {
			t.Fatalf("avoided = %d before the budget is spent, want 0", got)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := r.stats.NudgesAvoided(); got != 1 {
			t.Errorf("avoided = %d, want 1", got)
		}
	})
}
