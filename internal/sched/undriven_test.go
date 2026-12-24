package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// driverRun is the run of the driverOf cases.
const driverRun model.RunID = "a1-1"

// driverBacklog is the driver kind of a backlog task, named as its state.
const driverBacklog = model.DriverKind(model.TaskBacklog)

// see SCENARIOS WD-30
func TestDriverOf(t *testing.T) {
	working := model.Run{ID: driverRun, State: model.RunWorking}
	reported := model.Run{ID: driverRun, State: model.RunReported}
	cases := []struct {
		name string
		in   driverInput
		want model.DriverKind
	}{
		{name: "WD-30_a_working_run_drives", in: driverInput{state: model.TaskRunning, run: working}, want: model.DriverRun},
		{name: "WD-30_a_starting_run_drives", in: driverInput{state: model.TaskRunning,
			run: model.Run{ID: driverRun, State: model.RunStarting}}, want: model.DriverRun},
		{name: "WD-30_an_armed_timer_drives", in: driverInput{state: model.TaskRunning, run: reported, timers: 1},
			want: model.DriverTimer},
		{name: "WD-30_a_reconcile_repair_in_backoff_drives", in: driverInput{state: model.TaskPostMerge, repairing: true},
			want: model.DriverTimer},
		{name: "WD-30_a_lease_drives", in: driverInput{state: model.TaskGating, run: reported, leased: true},
			want: model.DriverLease},
		{name: "WD-30_an_open_question_drives", in: driverInput{state: model.TaskRunning, run: reported, asked: true},
			want: model.DriverQuestion},
		{name: "WD-30_a_merge_hold_drives", in: driverInput{state: model.TaskGating, run: reported, mergeHeld: true},
			want: model.DriverHold},
		{name: "WD-30_an_after_task_drives", in: driverInput{state: model.TaskQueued, afterOpen: true},
			want: model.DriverDependency},
		{name: "WD-30_a_ready_pr_waits_for_the_go", in: driverInput{state: model.TaskGating, run: reported, ready: true},
			want: model.DriverGo},
		{name: "WD-30_a_queued_task_has_its_queue_slot", in: driverInput{state: model.TaskQueued}, want: model.DriverQueue},
		{name: "WD-30_a_backlog_task_waits_in_the_backlog", in: driverInput{state: model.TaskBacklog},
			want: driverBacklog},
		{name: "WD-30_a_backlog_learn_task_with_its_question_is_the_questions",
			in: driverInput{state: model.TaskBacklog, asked: true}, want: model.DriverQuestion},
		{name: "WD-30_a_needs_owner_task_is_the_owners", in: driverInput{state: model.TaskNeedsOwner}, want: model.DriverOwner},
		{name: "WD-30_a_paused_task_is_the_owners", in: driverInput{state: model.TaskPaused}, want: model.DriverOwner},
		{name: "WD-30_the_fanin-567_shape_has_no_driver", in: driverInput{state: model.TaskRunning, run: reported}},
		{name: "WD-30_a_working_run_whose_pane_is_gone_does_not_drive",
			in: driverInput{state: model.TaskRunning, run: working, paneGone: true}},
		{name: "WD-30_an_idle_gating_task_has_no_driver", in: driverInput{state: model.TaskGating, run: reported}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := driverOf(tc.in); got != tc.want {
				t.Errorf("driverOf = %q, want %q", got, tc.want)
			}
		})
	}
}

// lateKept leaves run reported with a late done_pr that SC-20 already decided to keep: the fanin-567 shape, a
// running task with a reported run, a live pane and a late result nothing acts on.
func (r *mergeRig) lateKept(run model.Run) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunReported, ""); err != nil {
			return err
		}
		if err := tx.RecordLateResult(ctx, run.ID, donePR); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReconciled, Project: projAlpha,
			TaskID: run.TaskID, RunID: run.ID, Detail: ReconcileLateKept + string(run.ID)})
		return err
	})
	r.drained()
}

// see SCENARIOS WD-30, WD-31
func TestUndriven(t *testing.T) {
	t.Run("WD-30_the_fanin-567_shape_is_flagged_once_after_two_passes_and_counted", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.lateKept(run)
		r.advance(ReconcileEvery)
		r.drained()
		if got := r.fullEvents("a1", model.EventUndriven); len(got) != 0 {
			t.Fatalf("undriven after one pass = %d, want none", len(got))
		}
		if got := r.stats.NoDriver(); got != 1 {
			t.Errorf("tasks without driver = %d, want 1", got)
		}
		for range 4 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		got := r.fullEvents("a1", model.EventUndriven)
		if len(got) != 1 {
			t.Fatalf("undriven events = %d, want exactly one", len(got))
		}
		if a := got[0].Attrs[model.AttrRepair]; a != string(model.RepairTakeReport) {
			t.Errorf("repair = %q, want take_report", a)
		}
		if got[0].RunID != run.ID {
			t.Errorf("undriven run = %s, want %s", got[0].RunID, run.ID)
		}
		if n := r.stats.NoDriver(); n != 1 {
			t.Errorf("tasks without driver = %d, want 1", n)
		}
	})
	t.Run("WD-30_an_undriven_task_no_longer_holds_the_active_pr_slot", func(t *testing.T) {
		cfg := guardConfig()
		cfg.Projects[0].MaxActivePRs, cfg.Projects[0].MaxParkedPRs = 1, 2
		r, _ := widenRig(t, cfg, nil)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskPR(ctx, "a1", prNumber) })
		r.lateKept(run)
		r.addTask(ownerTask("a2"))
		r.drained()
		if got := r.task("a2").State; got != model.TaskQueued {
			t.Fatalf("a2 = %s before a1 is flagged, want queued behind the active PR", got)
		}
		for range 2 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
	})
	t.Run("WD-31_take_the_report_adopts_the_late_done_pr_and_starts_the_gate", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.lateKept(run)
		for range 2 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		if _, err := svc.RepairUndriven(context.Background(), "a1"); err != nil {
			t.Fatal(err)
		}
		r.until(r.hasEvent("a1", model.EventGateStarted))
		r.drained()
		if got := r.run(run.ID).Result; got == nil || got.Kind != model.ResultDonePR {
			t.Errorf("run result = %+v, want done_pr", got)
		}
		if got := r.fullEvents("a1", model.EventDriven); len(got) != 1 {
			t.Errorf("driven events = %d, want one", len(got))
		}
	})
	t.Run("WD-30_a_task_that_gets_a_driver_back_is_marked_driven_once", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.lateKept(run)
		for range 2 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		if _, err := svc.Ask(context.Background(), model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", RunID: run.ID,
			Kind: model.QuestionDialog, Question: "go on?", Options: []model.Option{{Label: "yes"}, {Label: "no"}}}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		got := r.fullEvents("a1", model.EventDriven)
		if len(got) != 1 || got[0].Attrs[model.AttrDriver] != string(model.DriverQuestion) {
			t.Errorf("driven events = %+v, want one naming the question", got)
		}
		if n := r.stats.NoDriver(); n != 0 {
			t.Errorf("tasks without driver = %d, want 0", n)
		}
	})
	t.Run("WD-30_a_restart_does_not_flag_the_task_again", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.lateKept(run)
		for range 2 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		r.restart()
		for range 3 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		if got := r.fullEvents("a1", model.EventUndriven); len(got) != 1 {
			t.Errorf("undriven events after a restart = %d, want one", len(got))
		}
		if n := r.stats.NoDriver(); n != 1 {
			t.Errorf("tasks without driver = %d, want 1", n)
		}
	})
	t.Run("WD-30_an_idle_gating_task_names_retry_gate", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskGating, ""); err != nil {
				return err
			}
			if err := tx.SetRunState(ctx, run.ID, model.RunReported, ""); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, run.ID, donePR)
		})
		r.drained()
		for range 2 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		got := r.fullEvents("a1", model.EventUndriven)
		if len(got) != 1 || got[0].Attrs[model.AttrRepair] != string(model.RepairRetryGate) {
			t.Errorf("undriven events = %+v, want one naming retry_gate; task %s, reconciled %q, driven %q", got, r.task("a1").State, r.events("a1", model.EventReconciled), r.events("a1", model.EventDriven))
		}
	})
	t.Run("WD-30_a_reported_run_with_nothing_to_adopt_names_resume", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, run.ID, model.RunReported, "")
		})
		r.drained()
		for range 2 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		got := r.fullEvents("a1", model.EventUndriven)
		if len(got) != 1 || got[0].Attrs[model.AttrRepair] != string(model.RepairResume) {
			t.Errorf("undriven events = %+v, want one naming resume", got)
		}
	})
}
