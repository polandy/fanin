package sched

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// verifyPassed records the passing outcome of a verify of run.
func (h *harness) verifyPassed(run model.Run) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: h.cfg.Projects[0].Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: "verify: pass",
			Attrs: model.Attrs{model.AttrVerifyOutcome: string(faninmcp.OutcomePass)}})
		return err
	})
}

func TestSilentStopDuringVerify(t *testing.T) {
	parallel(t)
	t.Run("AW-56_a_stop_while_verify_runs_is_not_judged", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.start()
		run := h.startOwner("a1")
		end, err := h.drainSw.BeginVerify(string(run.ID)) // the fake verify blocks until end
		if err != nil {
			t.Fatal(err)
		}
		h.send(run.Worker.Agent, idle())
		for range MaxFooterWaits + 2 {
			h.advance(FooterWait(h.cfg.Projects[0]))
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts while verify runs = %q, want none", got)
		}
		if got := h.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s while verify runs, want it left alone", got)
		}
		if got := h.run(run.ID).Budget.FooterWaits; got != 0 {
			t.Errorf("footer waits = %d, want 0: a verify wait spends no budget", got)
		}
		end()
		h.advance(FooterWait(h.cfg.Projects[0]))
		h.nudged(run.Worker.Agent, 1)
	})

	t.Run("AW-56_a_passed_verify_with_an_unpushed_head_sends_the_worker_to_push", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.up.commits = []string{"d3565f5e add the parser"}
		h.start()
		run := h.startOwner("a1")
		end, err := h.drainSw.BeginVerify(string(run.ID))
		if err != nil {
			t.Fatal(err)
		}
		h.send(run.Worker.Agent, idle())
		h.verifyPassed(run)
		end()
		h.advance(FooterWait(h.cfg.Projects[0]))
		got := h.nudged(run.Worker.Agent, 1)
		if want := []string{nudgeText(t, prompt.NudgeSecurePR)}; !cmp.Equal(got, want) {
			t.Errorf("prompts = %q, want the secure nudge first", got)
		}
		if got := h.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s, want no owner question", got)
		}
	})

	t.Run("AW-56_a_stop_without_a_verify_still_blocks", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.start()
		run := h.startOwner("a1")
		h.silentStop(run)
	})

	t.Run("AW-56_an_old_pass_without_a_verify_in_flight_gets_the_continue_nudge", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.up.commits = []string{"d3565f5e add the parser"}
		h.start()
		run := h.startOwner("a1")
		h.verifyPassed(run)
		h.send(run.Worker.Agent, idle())
		got := h.nudged(run.Worker.Agent, 1)
		if want := []string{nudgeText(t, prompt.NudgeContinue)}; !cmp.Equal(got, want) {
			t.Errorf("prompts = %q, want the continue nudge first", got)
		}
	})
}
