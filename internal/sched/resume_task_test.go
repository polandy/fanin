package sched

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/store"
)

const (
	resumeReason = "budget raised"
	flakyTask    = "fix the flaky test"
)

// resumeTask gives the owner's resume for id.
func (h *harness) resumeTask(id model.TaskID) {
	h.t.Helper()
	svc := owner.New(h.st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
	if err := svc.ResumeTask(h.t.Context(), id, resumeReason); err != nil {
		h.t.Fatal(err)
	}
}

// pauseOnBudget starts task id with one run allowed and spends it, so the task pauses.
func (h *harness) pauseOnBudget(run model.Run) {
	h.t.Helper()
	h.spend(run.ID, model.Budget{BillableTokens: 3_000_001})
	h.until(h.taskIn(run.TaskID, model.TaskPaused))
	h.until(h.stopped(run.Worker.Agent))
}

func TestResumeTask(t *testing.T) {
	parallel(t)
	t.Run("OA-11_a_resumed_paused_task_continues_with_the_handover_of_its_last_run", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.pk.res = pick.Result{Task: flakyTask}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: "picked"})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		run := h.run(RunID("a1", 1))
		h.pauseOnBudget(run)
		h.resumeTask("a1")
		next := RunID("a1", 2)
		h.until(h.runIn(next, model.RunWorking))
		if n := h.pk.calls(); n != 1 {
			t.Errorf("picker calls = %d, want the first pick only", n)
		}
		if got := h.run(next).Hint; got != run.Hint {
			t.Errorf("next hint = %q, want %q", got, run.Hint)
		}
		got := h.startSpec(AgentName("a1", 2)).Prompt
		for _, want := range []string{"Run 1 of this task ended: resumed by the owner: " + resumeReason,
			flakyTask} {
			if !strings.Contains(got, want) {
				t.Errorf("next prompt lacks %q:\n%s", want, got)
			}
		}
		if stops := h.rt.stops(); !slices.Equal(stops, []string{run.Worker.Agent}) {
			t.Errorf("stops = %v, want the paused pane once", stops)
		}
	})

	t.Run("OA-11_a_resumed_owner_task_keeps_its_prompt_and_pauses_again_on_a_spent_budget", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.pauseOnBudget(run)
		h.resumeTask("a1")
		next := RunID("a1", 2)
		h.until(h.runIn(next, model.RunWorking))
		if got := h.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(got, "do a1") ||
			!strings.Contains(got, "Run 1 of this task ended") {
			t.Errorf("next prompt lacks the owner prompt or the handover:\n%s", got)
		}
		h.spend(next, model.Budget{BillableTokens: 3_000_001})
		h.until(h.taskIn("a1", model.TaskPaused))
		want := "paused a1-2: token budget spent: 3000001 of 3000000 billable-weighted tokens (budgets.max_tokens_per_run); 1 of 1 runs used, 1 extra granted by the owner"
		if got := h.lastTaskDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
	})

	t.Run("OA-11_a_resumed_needs_owner_task_closes_the_pane_of_the_run_it_ended", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "blocked a1-1: no status")
		})
		h.quiet()
		h.resumeTask("a1")
		h.until(h.stopped(run.Worker.Agent))
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("ended run = %s, want %s", got, model.RunCanceled)
		}
	})
}
