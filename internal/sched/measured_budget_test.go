package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// seedLedger books one finished run per entry of billable for the project, shape pr and model opus. On a running
// loop it books each on the loop, so no step sees the ledger task queued and dispatches it.
func (h *harness) seedLedger(billable ...int64) {
	h.t.Helper()
	for _, b := range billable {
		h.seeded++
		id := model.TaskID(fmt.Sprintf("old%d", h.seeded))
		book := func(ctx context.Context) error { return h.bookLedger(ctx, id, b) }
		var err error
		if h.cancel != nil {
			h.onLoop(func(ctx context.Context) { err = book(ctx) })
		} else {
			err = book(h.t.Context())
		}
		if err != nil {
			h.t.Fatalf("book ledger run of %s: %v", id, err)
		}
	}
}

// bookLedger writes task id with one succeeded run of billable input tokens.
func (h *harness) bookLedger(ctx context.Context, id model.TaskID, billable int64) error {
	run := model.RunID(string(id) + "-run-1")
	err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task := model.Task{ID: id, Project: projAlpha, Shape: model.ShapePR, Title: "ledger " + string(id), Prompt: "ledger",
			OwnerTask: true}
		if err := tx.CreateTask(ctx, task); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1}); err != nil {
			return err
		}
		return tx.AddTokenUsage(ctx, model.TokenUsage{Project: projAlpha, TaskID: id, RunID: run, Shape: model.ShapePR,
			Model: modelOpus, Phase: model.PhaseImplementation, Label: "worker", TokenCount: model.TokenCount{Input: billable}})
	})
	if err != nil {
		return err
	}
	return errors.Join(h.exec(ctx, fmt.Sprintf(`UPDATE runs SET state = 'succeeded', ended_at = 1 WHERE id = '%s'`, run)),
		h.exec(ctx, fmt.Sprintf(`UPDATE tasks SET state = 'done' WHERE id = '%s'`, id)))
}

// overBudget is the level, median and tokens attrs of each token_over_budget event of id.
func (h *harness) overBudget(id model.TaskID) []model.Attrs {
	h.t.Helper()
	var out []model.Attrs
	for _, ev := range h.eventsOf(id, model.EventTokenOverBudget) {
		out = append(out, ev.Attrs)
	}
	return out
}

func overAttrs(level string, median, tokens int64) model.Attrs {
	return model.Attrs{model.AttrBudgetLevel: level, model.AttrBudgetMedian: strconv.FormatInt(median, 10),
		model.AttrBudgetTokens: strconv.FormatInt(tokens, 10)}
}

func measuredHarness(t *testing.T, seed ...int64) (*harness, model.Run) {
	t.Helper()
	h := newHarness(t, testConfig())
	h.seedLedger(seed...)
	h.start()
	h.addTask(model.Task{ID: "a1", Title: "owner a1", Prompt: promptA1, OwnerTask: true, OwnerModel: modelOpus})
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	return h, h.run(RunID("a1", 1))
}

func TestMeasuredTokenBudget(t *testing.T) {
	parallel(t)
	t.Run("AW-61_under_five_samples_gives_no_warning", func(t *testing.T) {
		h, run := measuredHarness(t, 100, 100, 100, 100)
		h.spend(run.ID, model.Budget{BillableTokens: 10_000})
		h.quiet()
		h.alive(run)
		if got := h.overBudget("a1"); len(got) != 0 {
			t.Errorf("token_over_budget attrs = %v, want none under %d samples", got, model.MinBudgetSamples)
		}
		if got := h.stats.TokenOverBudgets(model.BudgetLevel3x.Name); got != 0 {
			t.Errorf("3x counter = %d, want 0", got)
		}
	})

	t.Run("AW-61_the_3x_and_6x_crossings_fire_once_each", func(t *testing.T) {
		h, run := measuredHarness(t, 100, 100, 100, 100, 100)
		h.spend(run.ID, model.Budget{BillableTokens: 299})
		h.quiet()
		if got := h.overBudget("a1"); len(got) != 0 {
			t.Fatalf("attrs below 3x = %v, want none", got)
		}
		h.spend(run.ID, model.Budget{BillableTokens: 300})
		h.quiet()
		h.spend(run.ID, model.Budget{BillableTokens: 500})
		h.quiet()
		want := []model.Attrs{overAttrs("3x", 100, 300)}
		if got := h.overBudget("a1"); !cmp.Equal(got, want) {
			t.Fatalf("attrs at 3x = %v, want %v", got, want)
		}
		h.spend(run.ID, model.Budget{BillableTokens: 650})
		h.quiet()
		h.spend(run.ID, model.Budget{BillableTokens: 900})
		h.quiet()
		want = append(want, overAttrs("6x", 100, 650))
		if got := h.overBudget("a1"); !cmp.Equal(got, want) {
			t.Errorf("attrs at 6x = %v, want %v", got, want)
		}
		for level, n := range map[string]int64{"3x": 1, "6x": 1} {
			if got := h.stats.TokenOverBudgets(level); got != n {
				t.Errorf("%s counter = %d, want %d", level, got, n)
			}
		}
		h.alive(run)
	})

	t.Run("AW-61_one_report_past_both_levels_fires_both", func(t *testing.T) {
		h, run := measuredHarness(t, 100, 100, 100, 100, 100)
		h.spend(run.ID, model.Budget{BillableTokens: 700})
		h.quiet()
		want := []model.Attrs{overAttrs("3x", 100, 700), overAttrs("6x", 100, 700)}
		if got := h.overBudget("a1"); !cmp.Equal(got, want) {
			t.Errorf("attrs = %v, want %v", got, want)
		}
	})

	t.Run("AW-61_the_median_updates_after_new_runs", func(t *testing.T) {
		h, run := measuredHarness(t, 100, 100, 100, 100, 100)
		h.seedLedger(1000, 1000, 1000, 1000, 1000, 1000)
		h.spend(run.ID, model.Budget{BillableTokens: 400})
		h.quiet()
		if got := h.overBudget("a1"); len(got) != 0 {
			t.Fatalf("attrs against the moved median = %v, want none", got)
		}
		h.spend(run.ID, model.Budget{BillableTokens: 3000})
		h.quiet()
		want := []model.Attrs{overAttrs("3x", 1000, 3000)}
		if got := h.overBudget("a1"); !cmp.Equal(got, want) {
			t.Errorf("attrs = %v, want %v", got, want)
		}
	})

	t.Run("AW-61_a_warning_that_cannot_be_written_holds_the_check_and_is_retried", func(t *testing.T) {
		h, run := measuredHarness(t, 100, 100, 100, 100, 100)
		h.sql(`CREATE TRIGGER fault_over_budget BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = 'token_over_budget')
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		h.spend(run.ID, model.Budget{BillableTokens: 300})
		h.until(h.logged(stepFailed))
		if got := h.overBudget("a1"); len(got) != 0 {
			t.Fatalf("attrs while the write fails = %v, want none", got)
		}
		h.sql(`DROP TRIGGER fault_over_budget`)
		h.advance(RetryAfter)
		h.until(func() bool { return len(h.overBudget("a1")) == 1 })
	})
}
