package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// askAs records a tool question of run, as its worker's fanin_ask would.
func (h *harness) askAs(run model.Run, text string) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: run.TaskID, RunID: run.ID, Kind: model.QuestionTool,
			Question: text, Options: []model.Option{{Label: "yes"}, {Label: "no"}}})
		return err
	})
}

// stallTwice drives run through its stall nudge and its handover.
func (h *harness) stallTwice(run model.Run) {
	h.t.Helper()
	h.send(run.Worker.Agent, quietStall(""))
	h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
	h.send(run.Worker.Agent, quietStall("waiting for the answer"))
}

// see SCENARIOS AW-40, AW-41
func TestRunawayRuns(t *testing.T) {
	parallel(t)
	t.Run("AW-40_two_runs_asking_the_same_question_park_the_task_with_one_owner_question", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 6
		h := newHarness(t, cfg)
		h.start()
		first := h.startOwner("a1")
		h.askAs(first, "Which  database\nshould I use?")
		h.stallTwice(first)
		second := RunID("a1", 2)
		h.until(h.runIn(second, model.RunWorking))
		h.askAs(h.run(second), "which database should i use?")
		h.stallTwice(h.run(second))
		h.until(h.taskIn("a1", model.TaskPaused))
		if got := len(h.runs("a1")); got != 2 {
			t.Errorf("runs = %d, want 2: no third run starts", got)
		}
		q := h.stuckQuestion("a1")
		if !strings.Contains(q.Question, "which database should i use?") || !strings.Contains(q.Question, "2 runs") {
			t.Errorf("question = %q, want the repeated lead and the run count", q.Question)
		}
		if got, want := labels(q), []string{owner.StuckCancel, owner.StuckRedirect}; !cmp.Equal(got, want) {
			t.Errorf("options = %q, want %q", got, want)
		}
		if !q.Options[1].FreeText || !q.AllowText {
			t.Errorf("redirect = %+v allow text %v, want a free-text option", q.Options[1], q.AllowText)
		}
		if got := h.lastTaskDetail("a1"); !strings.HasPrefix(got, RunawayDetail) {
			t.Errorf("task detail = %q, want it to lead with %q", got, RunawayDetail)
		}
		if got := len(h.openQuestions()); got != 1 {
			t.Errorf("open questions = %d, want exactly the one parking question", got)
		}
	})

	t.Run("AW-41_different_questions_keep_spawning_runs", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 6
		h := newHarness(t, cfg)
		h.start()
		first := h.startOwner("a1")
		h.askAs(first, "Which database?")
		h.stallTwice(first)
		second := RunID("a1", 2)
		h.until(h.runIn(second, model.RunWorking))
		h.askAs(h.run(second), "Which port?")
		h.stallTwice(h.run(second))
		h.until(h.runIn(RunID("a1", 3), model.RunWorking))
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
	})
}
