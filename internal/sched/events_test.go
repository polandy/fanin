package sched

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// ghostRun names no run: a progress event for it fails its handler every time.
const ghostRun model.RunID = "ghost-1"

// gammaConfig is testConfig with a second fanin project gamma.
func gammaConfig() config.Config {
	cfg := testConfig()
	gamma := cfg.Projects[0]
	gamma.Name, gamma.Path = projGamma, pathGamma
	cfg.Projects = append(cfg.Projects, gamma)
	return cfg
}

// stall moves run to stalled with its first nudge.
func (h *harness) stall(run model.Run) {
	h.t.Helper()
	h.send(run.Worker.Agent, quietStall(""))
	h.until(h.runIn(run.ID, model.RunStalled))
}

// appendEvents commits evs in one transaction.
func (h *harness) appendEvents(evs ...model.Event) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, ev := range evs {
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		return nil
	})
}

func progressOf(project string, task model.TaskID, run model.RunID) model.Event {
	return model.Event{Type: model.EventProgress, Project: project, TaskID: task, RunID: run, Detail: "still going"}
}

func (h *harness) failures() int { return strings.Count(h.logs.String(), stepFailed) }

func TestEventCursor(t *testing.T) {
	parallel(t)
	t.Run("FP-10_event_committed_before_a_stop_is_applied_after_the_restart", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.stall(run)
		h.stop()
		h.appendEvents(progressOf(projAlpha, run.TaskID, run.ID))
		h.restartWith(func(*fakeRuntime) {})
		h.quiet()
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working: the progress committed while fanind was down is applied", got)
		}
	})

	t.Run("FP-10_applied_events_are_not_applied_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.stall(run)
		h.restart()
		h.quiet()
		if got := h.run(run.ID).State; got != model.RunStalled {
			t.Errorf("run = %s, want stalled: the events before the stop were applied before it", got)
		}
	})
}

func TestPoisonEvent(t *testing.T) {
	parallel(t)
	t.Run("FP-11_failing_event_is_quarantined_and_later_events_move", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.stall(run)
		h.appendEvents(progressOf(projAlpha, run.TaskID, ghostRun), progressOf(projAlpha, run.TaskID, run.ID))
		for n := 1; n < EventAttempts; n++ {
			h.until(func() bool { return h.failures() >= n })
			if got := h.run(run.ID).State; got != model.RunStalled {
				t.Fatalf("run = %s after %d failures, want stalled behind the failing event", got, n)
			}
			h.clk.Advance(RetryAfter)
		}
		h.until(h.hasEvent(run.TaskID, model.EventQuarantined))
		h.until(h.runIn(run.ID, model.RunWorking))
		got := h.events(run.TaskID, model.EventQuarantined)
		if len(got) != 1 || !strings.Contains(got[0], string(model.EventProgress)) ||
			!strings.Contains(got[0], string(ghostRun)) {
			t.Errorf("quarantine events = %q, want one naming the progress event and its run", got)
		}
		h.until(h.hasEvent(run.TaskID, model.EventNotified))
		if !slices.ContainsFunc(h.nt.sent(), func(n notify.Note) bool {
			return n.TaskID == run.TaskID && strings.Contains(n.Text, "quarantined")
		}) {
			t.Errorf("notes = %+v, want one naming the quarantined event", h.nt.sent())
		}
		if n := h.failures(); n != EventAttempts-1 {
			t.Errorf("failed steps = %d, want %d", n, EventAttempts-1)
		}
	})

	t.Run("FP-11_quarantined_event_stays_skipped_after_a_restart", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.appendEvents(progressOf(projAlpha, run.TaskID, ghostRun))
		for n := 1; n < EventAttempts; n++ {
			h.until(func() bool { return h.failures() >= n })
			h.clk.Advance(RetryAfter)
		}
		h.until(h.hasEvent(run.TaskID, model.EventQuarantined))
		before := h.failures()
		h.restart()
		h.quiet()
		if n := h.failures(); n != before {
			t.Errorf("failed steps after the restart = %d, want %d: the quarantined event is not read again", n, before)
		}
	})
}

func TestProjectHold(t *testing.T) {
	parallel(t)
	t.Run("FP-12_error_in_one_project_holds_only_that_project", func(t *testing.T) {
		h := newHarness(t, gammaConfig())
		h.start()
		a := h.startOwner("a1")
		g := ownerTask("g1")
		g.Project = projGamma
		h.addTask(g)
		h.until(h.runIn(RunID("g1", 1), model.RunWorking))
		gr := h.run(RunID("g1", 1))
		h.stall(a)
		h.stall(gr)
		h.appendEvents(progressOf(projGamma, gr.TaskID, ghostRun), progressOf(projGamma, gr.TaskID, gr.ID),
			progressOf(projAlpha, a.TaskID, a.ID))
		h.until(h.runIn(a.ID, model.RunWorking))
		h.until(func() bool { return h.failures() >= 1 })
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if got := h.run(gr.ID).State; got != model.RunStalled {
			t.Errorf("gamma run = %s, want stalled behind gamma's failing event", got)
		}
		h.clk.Advance(RetryAfter)
		h.until(func() bool { return h.failures() >= 2 })
		if got := h.run(gr.ID).State; got != model.RunStalled {
			t.Errorf("gamma run = %s after the retry, want stalled: the event fails again", got)
		}
	})
}
