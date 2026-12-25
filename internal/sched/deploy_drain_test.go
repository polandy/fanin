package sched

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// deployDrainSpan is how long the drains of these tests last.
const deployDrainSpan = 2 * time.Hour

// startDeployDrain starts a deploy drain of deployDrainSpan at the clock's now and waits until a loop step that
// began after it has seen it.
func (h *harness) startDeployDrain() {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.StartDeployDrain(ctx, deployDrainSpan)
		return err
	})
	h.quiet()
}

// see SCENARIOS DP-18
func TestDeployDrain(t *testing.T) {
	parallel(t)
	t.Run("DP-18_a_drain_starts_no_worker_until_it_expires_and_ends_by_itself", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startDeployDrain()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.quiet()
		h.advance(deployDrainSpan - time.Second)
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Fatalf("runs before the deadline = %v, want none", runs)
		}
		if n := len(h.daemonEvents(model.EventDrainEnded)); n != 0 {
			t.Fatalf("drain_ended before the deadline = %d, want 0", n)
		}
		h.advance(time.Second)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if n := len(h.daemonEvents(model.EventDrainEnded)); n != 1 {
			t.Errorf("drain_ended = %d, want 1", n)
		}
		if _, on, err := h.st.DeployDrain(t.Context()); err != nil || on {
			t.Errorf("drain after expiry = %v %v, want off", on, err)
		}
	})
	t.Run("DP-18_a_restart_keeps_the_drain", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startDeployDrain()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.advance(time.Hour)
		h.restart()
		h.advance(time.Hour - time.Second)
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Fatalf("runs after the restart, before the deadline = %v, want none", runs)
		}
		h.advance(time.Second)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})
	t.Run("DP-18_a_drain_holds_back_the_auto_resume_of_a_pause", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPauseUntil(ctx, projAlpha, h.clk.Now().Add(time.Hour))
			return err
		})
		h.start()
		h.startDeployDrain()
		h.advance(time.Hour)
		if paused, err := h.st.Paused(t.Context(), projAlpha); err != nil || !paused {
			t.Fatalf("paused at the pause deadline inside a drain = %v %v, want still paused", paused, err)
		}
		h.advance(time.Hour)
		h.until(func() bool {
			paused, err := h.st.Paused(t.Context(), projAlpha)
			return err == nil && !paused
		})
	})
	t.Run("DP-18_a_drain_holds_back_the_auto_answer", func(t *testing.T) {
		h := autoHarness(t, true)
		h.retryableQuestion(ownerTask("a1"))
		h.startDeployDrain()
		h.advance(deployDrainSpan - time.Second)
		if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 {
			t.Fatalf("auto_answered inside the drain = %v, want none", got)
		}
		h.advance(time.Second)
		h.until(func() bool { return len(h.events("a1", model.EventAutoAnswered)) == 1 })
	})
}

// see SCENARIOS DP-18
func TestDeployDrainKeepsReads(t *testing.T) {
	parallel(t)
	t.Run("DP-18_a_drain_blocks_a_spawn_but_not_a_gate_read", func(t *testing.T) {
		r, _ := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.start()
		run := r.startPR("a1", "")
		r.startDeployDrain()
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		r.addTask(model.Task{ID: "a2", Title: titleLoop})
		r.quiet()
		if runs := r.runs("a2"); len(runs) != 0 {
			t.Errorf("runs of a2 inside the drain = %v, want none", runs)
		}
	})
}
