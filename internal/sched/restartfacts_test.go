package sched

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// endedRun adds run number 1 of task id, ended, with result res when set.
func (h *harness) endedRun(id model.TaskID, res *model.Result) model.Run {
	h.t.Helper()
	run := model.Run{ID: RunID(id, 1), TaskID: id, Number: 1, Slot: 1, State: model.RunRolledOver}
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateRun(ctx, run); err != nil {
			return err
		}
		if res == nil {
			return nil
		}
		return tx.SetLateResult(ctx, run.ID, *res)
	})
	return h.run(run.ID)
}

func TestRestartReadsTaskLoop(t *testing.T) {
	parallel(t)
	t.Run("RP-35_timers_handover_and_restart_decide_from_task_loop_and_runs_not_from_the_event_log", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.parkedTask("r1")
		run := h.endedRun("r1", nil)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			evs := []model.Event{
				{Type: model.EventGateVerdict, Detail: "green #7"},
				{Type: model.EventGateRetried, Detail: "retry"},
				{Type: model.EventRunState, RunID: run.ID, Detail: StalledDetail + "quiet"},
				{Type: model.EventProgress, RunID: run.ID, Attrs: model.Attrs{model.AttrVerifyStep: "lint"}},
				{Type: model.EventProgress, RunID: run.ID,
					Attrs: model.Attrs{model.AttrVerifyOutcome: string(faninmcp.OutcomeFail)}},
				{Type: model.EventProgress, RunID: run.ID, Detail: "fixing lint"},
			}
			for _, ev := range evs {
				ev.Project, ev.TaskID = projAlpha, "r1"
				if _, err := tx.AppendEvent(ctx, ev); err != nil {
					return err
				}
			}
			return nil
		})
		h.sql(`DELETE FROM events WHERE task_id = 'r1'`)
		h.onLoop(func(ctx context.Context) {
			if cut, err := h.s.readCutOff(ctx, "r1"); err != nil || !cut {
				t.Errorf("readCutOff = %v %v, want true: a retry after the verdict", cut, err)
			}
			ho, err := h.s.handover(ctx, run, "budget")
			if err != nil {
				t.Fatalf("handover: %v", err)
			}
			want := []string{fmt.Sprintf("run %s: %squiet", run.ID, StalledDetail)}
			if diff := cmp.Diff(want, ho.Errors); diff != "" {
				t.Errorf("handover errors without the event log (-want +got):\n%s", diff)
			}
			if wantStep := fmt.Sprintf(failedStep, "lint", faninmcp.OutcomeFail); ho.FailedStep != wantStep ||
				ho.State != "fixing lint" {
				t.Errorf("handover = step %q state %q, want %q and the run's last progress", ho.FailedStep, ho.State,
					wantStep)
			}
		})
	})

	t.Run("RP-36_a_missing_task_loop_row_is_an_error_never_a_default", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.start()
		h.parkedTask("r2")
		run := h.endedRun("r2", &model.Result{Kind: model.ResultDonePR, PR: 7})
		h.sql(`DELETE FROM task_loop WHERE task_id = 'r2'`)
		task := h.task("r2")
		h.onLoop(func(ctx context.Context) {
			if _, err := h.s.readCutOff(ctx, "r2"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("readCutOff = %v, want ErrNotFound", err)
			}
			if err := h.s.goWhileDown(ctx, h.alpha(), task); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("goWhileDown = %v, want ErrNotFound", err)
			}
			if err := h.s.resumePostMerge(ctx, h.alpha(), task); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("resumePostMerge = %v, want ErrNotFound", err)
			}
			if _, err := h.s.handover(ctx, run, "budget"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("handover = %v, want ErrNotFound", err)
			}
		})
	})
}
