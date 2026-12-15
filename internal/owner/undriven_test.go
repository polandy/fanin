package owner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const latePR = 77

// undriven leaves t1 running with run r1 reported (no result), a late done_pr of latePR and an undriven event that
// names repair: the fanin-567 shape.
func (e *env) undriven(t *testing.T, repair model.UndrivenRepair) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, runID, model.RunWorking, ""); err != nil {
			return err
		}
		if err := tx.SetRunState(ctx, runID, model.RunReported, ""); err != nil {
			return err
		}
		if err := tx.RecordLateResult(ctx, runID, model.Result{Kind: model.ResultDonePR, PR: latePR}); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: proj, TaskID: taskID, RunID: runID,
			Detail: "nothing drives this task", Attrs: model.Attrs{model.AttrRepair: string(repair),
				model.AttrTaskState: string(model.TaskRunning), model.AttrRunState: string(model.RunReported)}})
		return err
	})
}

func (e *env) tx(t *testing.T, fn func(context.Context, *store.Tx) error) {
	t.Helper()
	if err := e.st.Transition(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS WD-30
func TestRepairUndriven(t *testing.T) {
	ctx := context.Background()
	t.Run("WD-30_take_the_report_adopts_the_late_done_pr_and_starts_the_gate", func(t *testing.T) {
		e := newEnv(t)
		e.undriven(t, model.RepairTakeReport)
		got, err := e.svc.RepairUndriven(ctx, taskID)
		if err != nil || got != model.RepairTakeReport {
			t.Fatalf("RepairUndriven = %q, %v; want take_report, nil", got, err)
		}
		run, err := e.st.Run(ctx, runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Result == nil || run.Result.Kind != model.ResultDonePR || run.Result.PR != latePR {
			t.Errorf("run result = %+v, want done_pr #%d", run.Result, latePR)
		}
		if n := len(e.events(t, model.EventGateRetried)); n != 1 {
			t.Errorf("gate_retried events = %d, want 1", n)
		}
		if d := e.events(t, model.EventDriven); len(d) != 1 {
			t.Errorf("driven events = %q, want 1", d)
		}
		if _, err := e.svc.RepairUndriven(ctx, taskID); !errors.Is(err, ErrHasDriver) {
			t.Errorf("second repair = %v, want ErrHasDriver", err)
		}
	})
	t.Run("WD-30_retry_gate_gates_the_reported_done_pr_again", func(t *testing.T) {
		e := newEnv(t)
		e.reportPR(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: proj, TaskID: taskID, RunID: runID,
				Detail: "nothing drives this task", Attrs: model.Attrs{model.AttrRepair: string(model.RepairRetryGate),
					model.AttrTaskState: string(model.TaskRunning), model.AttrRunState: string(model.RunReported)}})
			return err
		})
		if _, err := e.svc.RepairUndriven(ctx, taskID); err != nil {
			t.Fatal(err)
		}
		if n := len(e.events(t, model.EventGateRetried)); n != 1 {
			t.Errorf("gate_retried events = %d, want 1", n)
		}
	})
	t.Run("WD-30_resume_ends_the_open_run_and_queues_the_task", func(t *testing.T) {
		e := newEnv(t)
		e.undriven(t, model.RepairResume)
		if _, err := e.svc.RepairUndriven(ctx, taskID); err != nil {
			t.Fatal(err)
		}
		if s := e.state(t); s != model.TaskQueued {
			t.Errorf("state = %s, want queued", s)
		}
		run, err := e.st.Run(ctx, runID)
		if err != nil || run.State != model.RunCanceled {
			t.Errorf("run = %s, %v; want canceled", run.State, err)
		}
	})
	refused := []struct {
		name   string
		before func(t *testing.T, e *env)
		want   string
	}{
		{name: "WD-30_a_repair_without_an_undriven_episode_is_refused", want: "not flagged undriven"},
		{name: "WD-30_a_repair_after_the_driver_came_back_is_refused", want: "has a driver again",
			before: func(t *testing.T, e *env) {
				e.undriven(t, model.RepairTakeReport)
				e.tx(t, func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDriven, Project: proj, TaskID: taskID,
						Detail: "driver back: run", Attrs: model.Attrs{model.AttrDriver: string(model.DriverRun)}})
					return err
				})
			}},
		{name: "WD-30_a_repair_on_a_task_with_an_open_question_is_refused", want: "open question",
			before: func(t *testing.T, e *env) {
				e.undriven(t, model.RepairTakeReport)
				e.ask(t, model.QuestionDialog, false)
			}},
		{name: "WD-30_a_repair_on_a_task_whose_state_moved_is_refused", want: "is gating",
			before: func(t *testing.T, e *env) {
				e.undriven(t, model.RepairTakeReport)
				e.tx(t, func(ctx context.Context, tx *store.Tx) error {
					return tx.SetTaskState(ctx, taskID, model.TaskGating, "")
				})
			}},
		{name: "WD-30_a_repair_on_a_task_with_a_live_lease_is_refused", want: "lease",
			before: func(t *testing.T, e *env) {
				e.undriven(t, model.RepairTakeReport)
				if _, err := e.st.TakeLease(ctx, store.LeaseRequest{Kind: model.LeaseMerge, Project: proj, TaskID: taskID,
					Term: time.Hour}); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "WD-30_a_repair_on_a_task_with_a_driving_timer_is_refused", want: "timer",
			before: func(t *testing.T, e *env) {
				e.undriven(t, model.RepairTakeReport)
				e.tx(t, func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.ArmTimer(ctx, store.Timer{Project: proj, TaskID: taskID, Kind: "gate_retry",
						DueAt: time.Date(2026, 3, 4, 6, 0, 0, 0, time.UTC)})
					return err
				})
			}},
		{name: "WD-30_a_repair_on_a_task_whose_run_moved_is_refused", want: "it moved on",
			before: func(t *testing.T, e *env) {
				e.undriven(t, model.RepairTakeReport)
				e.tx(t, func(ctx context.Context, tx *store.Tx) error {
					return tx.SetRunState(ctx, runID, model.RunWorking, "")
				})
			}},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if tc.before != nil {
				tc.before(t, e)
			}
			_, err := e.svc.RepairUndriven(ctx, taskID)
			if !errors.Is(err, ErrHasDriver) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("RepairUndriven = %v, want ErrHasDriver naming %q", err, tc.want)
			}
			if n := len(e.events(t, model.EventGateRetried)); n != 0 {
				t.Errorf("gate_retried events = %d, want none", n)
			}
		})
	}
	t.Run("WD-30_a_state_budget_watchdog_is_no_driver", func(t *testing.T) {
		e := newEnv(t)
		e.undriven(t, model.RepairTakeReport)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: proj, TaskID: taskID, Kind: stateBudgetTimer,
				DueAt: time.Date(2026, 3, 4, 6, 0, 0, 0, time.UTC)})
			return err
		})
		if _, err := e.svc.RepairUndriven(ctx, taskID); err != nil {
			t.Fatalf("RepairUndriven = %v, want the watchdog ignored", err)
		}
	})
	mismatched := []struct {
		name   string
		repair model.UndrivenRepair
		setup  func(t *testing.T, e *env)
	}{
		{name: "WD-30_take_the_report_without_a_late_done_pr_is_refused", repair: model.RepairTakeReport,
			setup: func(t *testing.T, e *env) {
				e.tx(t, func(ctx context.Context, tx *store.Tx) error {
					if err := tx.SetRunState(ctx, runID, model.RunWorking, ""); err != nil {
						return err
					}
					return tx.SetRunState(ctx, runID, model.RunReported, "")
				})
			}},
		{name: "WD-30_take_the_report_of_a_late_result_without_a_pr_is_refused", repair: model.RepairTakeReport,
			setup: func(t *testing.T, e *env) {
				e.tx(t, func(ctx context.Context, tx *store.Tx) error {
					if err := tx.SetRunState(ctx, runID, model.RunWorking, ""); err != nil {
						return err
					}
					if err := tx.SetRunState(ctx, runID, model.RunReported, ""); err != nil {
						return err
					}
					return tx.RecordLateResult(ctx, runID, model.Result{Kind: model.ResultNothing, Text: "none"})
				})
			}},
		{name: "WD-30_retry_gate_without_a_reported_pr_is_refused", repair: model.RepairRetryGate,
			setup: func(t *testing.T, e *env) {
				e.tx(t, func(ctx context.Context, tx *store.Tx) error {
					if err := tx.SetRunState(ctx, runID, model.RunWorking, ""); err != nil {
						return err
					}
					return tx.SetRunState(ctx, runID, model.RunReported, "")
				})
			}},
	}
	for _, tc := range mismatched {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			tc.setup(t, e)
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: proj, TaskID: taskID,
					RunID: runID, Detail: "no driver", Attrs: model.Attrs{model.AttrRepair: string(tc.repair),
						model.AttrTaskState: string(model.TaskRunning), model.AttrRunState: string(model.RunReported)}})
				return err
			})
			if _, err := e.svc.RepairUndriven(ctx, taskID); !errors.Is(err, ErrNotWaiting) {
				t.Fatalf("RepairUndriven = %v, want ErrNotWaiting", err)
			}
			if d := e.events(t, model.EventDriven); len(d) != 0 {
				t.Errorf("driven events = %q, want none after a refused repair", d)
			}
		})
	}
	t.Run("WD-30_retry_gate_moves_a_gating_task_back_to_running", func(t *testing.T) {
		e := newEnv(t)
		e.reportPR(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, taskID, model.TaskGating, ""); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: proj, TaskID: taskID, RunID: runID,
				Detail: "idle gate", Attrs: model.Attrs{model.AttrRepair: string(model.RepairRetryGate),
					model.AttrTaskState: string(model.TaskGating), model.AttrRunState: string(model.RunReported)}})
			return err
		})
		if _, err := e.svc.RepairUndriven(ctx, taskID); err != nil {
			t.Fatal(err)
		}
		if s := e.state(t); s != model.TaskRunning {
			t.Errorf("state = %s, want running", s)
		}
	})
}
