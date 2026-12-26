package sched

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestPauseExpiry(t *testing.T) {
	parallel(t)
	const span = 2 * time.Hour
	pauseFor := func(h *harness) {
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPauseUntil(ctx, projAlpha, h.clk.Now().Add(span))
			return err
		})
	}
	autoResumes := func(h *harness) int {
		evs, err := h.st.EventsAfter(h.t.Context(), 0, 1000)
		if err != nil {
			h.t.Fatal(err)
		}
		n := 0
		for _, e := range evs {
			if e.Type == model.EventProjectResumed && e.Detail == store.ResumeAutoDetail {
				n++
			}
		}
		return n
	}
	t.Run("FP-13_auto_resume_at_the_deadline_and_not_before", func(t *testing.T) {
		h := newHarness(t, testConfig())
		pauseFor(h)
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(func() bool {
			paused, err := h.st.Paused(t.Context(), projAlpha)
			return err == nil && !paused
		})
		h.advance(span - time.Second)
		if runs := h.runs("a1"); len(runs) != 0 || autoResumes(h) != 0 {
			t.Fatalf("before the deadline: %d runs, %d auto-resumes, want none", len(runs), autoResumes(h))
		}
		h.advance(time.Second)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if n := autoResumes(h); n != 1 {
			t.Errorf("auto-resumes = %d, want 1", n)
		}
	})
	t.Run("FP-14_manual_resume_clears_the_expiry", func(t *testing.T) {
		h := newHarness(t, testConfig())
		pauseFor(h)
		h.start()
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.Resume(ctx, projAlpha) })
		h.advance(span)
		if n := autoResumes(h); n != 0 {
			t.Errorf("auto-resumes after a manual resume = %d, want 0", n)
		}
	})
	t.Run("FP-15_restart_keeps_the_expiry", func(t *testing.T) {
		h := newHarness(t, testConfig())
		pauseFor(h)
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(func() bool {
			paused, err := h.st.Paused(t.Context(), projAlpha)
			return err == nil && !paused
		})
		h.advance(time.Hour)
		h.restart()
		h.advance(time.Hour - time.Second)
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Fatalf("restarted before the deadline: runs %v, want none", runs)
		}
		h.advance(time.Second)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if n := autoResumes(h); n != 1 {
			t.Errorf("auto-resumes = %d, want 1", n)
		}
	})
}
