package metrics_test

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS OB-30
func TestTaskStateAge(t *testing.T) {
	t.Run("OB-30_max_age_per_project_and_state_at_scrape_time", func(t *testing.T) {
		st := openStore(t) // stamps every write 2026-03-04T05:06:07Z
		transition(t, st, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "t", Shape: model.ShapePR})
		})
		transition(t, st, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "t", Shape: model.ShapePR}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "a2", model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a2", model.TaskDone, "")
		})
		clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC).Add(90 * time.Second))
		body := scrapeWith(t, st, metrics.WithFacts(st), metrics.WithLoop(&metrics.Loop{}, clk))
		state := func(s model.TaskState) string {
			return `fanin_task_state_age_seconds{project="alpha",state="` + string(s) + `"} `
		}
		for _, want := range []string{state(model.TaskQueued) + "90", state(model.TaskRunning) + "0", state(model.TaskGating) + "0"} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
		if hasLine(body, state(model.TaskDone)+"0") || hasLine(body, state(model.TaskCanceled)+"0") {
			t.Errorf("a finished state has no age:\n%s", body)
		}
		clk.Advance(time.Hour)
		body = scrapeWith(t, st, metrics.WithFacts(st), metrics.WithLoop(&metrics.Loop{}, clk))
		if want := state(model.TaskQueued) + "3690"; !hasLine(body, want) {
			t.Errorf("an hour later metrics lack %q:\n%s", want, body)
		}
	})
}
