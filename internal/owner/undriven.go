package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ErrHasDriver refuses the repair of a task that is not undriven, or no longer (SCENARIOS WD-31).
var ErrHasDriver = errors.New("owner: task has a driver")

// RepairDetail leads the detail of the events an owner repair appends; the repair follows.
const RepairDetail = "owner repair of an undriven task: "

// stateBudgetTimer is the sched's watchdog timer kind, which drives nothing.
const stateBudgetTimer = "state_budget"

// RepairUndriven runs the repair the open undriven episode of task id names and ends the episode, in one
// transaction; it refuses with ErrHasDriver when the task has a driver again (SCENARIOS WD-31).
func (s *Service) RepairUndriven(ctx context.Context, id model.TaskID) (model.UndrivenRepair, error) {
	if err := s.liveDriver(ctx, id); err != nil {
		return "", fmt.Errorf("owner: repair task %q: %w", id, err)
	}
	var repair model.UndrivenRepair
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		ev, task, run, err := openEpisode(ctx, tx, id)
		if err != nil {
			return err
		}
		repair = model.UndrivenRepair(ev.Attrs[model.AttrRepair])
		detail := RepairDetail + string(repair)
		switch repair {
		case model.RepairTakeReport:
			err = takeReportTx(ctx, tx, task, run, detail)
		case model.RepairRetryGate:
			err = regateTx(ctx, tx, task, run, detail)
		default:
			err = resumeBody(ctx, tx, task, detail, nil)
		}
		if err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventDriven, Project: task.Project, TaskID: id,
			Detail: detail, Attrs: model.Attrs{model.AttrDriver: string(model.DriverRepair)}})
		return err
	})
	if err != nil {
		return "", fmt.Errorf("owner: repair task %q: %w", id, err)
	}
	return repair, nil
}

// liveDriver refuses a task with a live lease or a driving timer, which the transaction cannot read.
func (s *Service) liveDriver(ctx context.Context, id model.TaskID) error {
	leases, err := s.store.Leases(ctx)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(leases, func(l store.Lease) bool { return l.TaskID == id }); i >= 0 {
		return fmt.Errorf("%w: its %s lease is held until %s; wait for it to end", ErrHasDriver, leases[i].Kind,
			leases[i].ExpiresAt.UTC().Format(time.RFC3339))
	}
	timers, err := s.store.ArmedTimers(ctx)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(timers, func(t store.Timer) bool { return t.TaskID == id && t.Kind != stateBudgetTimer }); i >= 0 {
		return fmt.Errorf("%w: its %s timer fires at %s; wait for it", ErrHasDriver, timers[i].Kind,
			timers[i].DueAt.UTC().Format(time.RFC3339))
	}
	return nil
}

// openEpisode is the newest undriven event of task id with the task and its newest run, when the episode is open
// and nothing moved since.
func openEpisode(ctx context.Context, tx *store.Tx, id model.TaskID) (model.Event, model.Task, model.Run, error) {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return model.Event{}, task, model.Run{}, err
	}
	if task.State == model.TaskBacklog {
		return model.Event{}, task, model.Run{}, fmt.Errorf("%w: task %q is parked in the backlog; queue it with fanin task promote %s",
			ErrHasDriver, id, id)
	}
	u, err := tx.LastTaskEvent(ctx, id, model.EventUndriven)
	if errors.Is(err, store.ErrNotFound) {
		return u, task, model.Run{}, fmt.Errorf("%w: task %q is not flagged undriven; fanin why %s names its driver",
			ErrHasDriver, id, id)
	}
	if err != nil {
		return u, task, model.Run{}, err
	}
	d, err := tx.LastTaskEvent(ctx, id, model.EventDriven)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return u, task, model.Run{}, err
	}
	if !model.UndrivenOpen(u, true, d, err == nil) {
		return u, task, model.Run{}, fmt.Errorf("%w: task %q has a driver again (%s); nothing to repair", ErrHasDriver,
			id, d.Detail)
	}
	if q, err := tx.OpenTaskQuestions(ctx, id); err != nil || len(q) > 0 {
		if err != nil {
			return u, task, model.Run{}, err
		}
		return u, task, model.Run{}, fmt.Errorf("%w: task %q has open question %s; answer it instead", ErrHasDriver,
			id, q[0].ID)
	}
	if string(task.State) != u.Attrs[model.AttrTaskState] {
		return u, task, model.Run{}, fmt.Errorf("%w: task %q is %s, not %s as when it was flagged; it moved on",
			ErrHasDriver, id, task.State, u.Attrs[model.AttrTaskState])
	}
	run, err := tx.LatestRun(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return u, task, run, err
	}
	if run.ID != u.RunID || (run.ID != "" && string(run.State) != u.Attrs[model.AttrRunState]) {
		return u, task, run, fmt.Errorf("%w: the newest run of task %q is %s %s, not %s as when it was flagged; it moved on",
			ErrHasDriver, id, run.ID, run.State, u.RunID)
	}
	return u, task, run, nil
}

// takeReportTx stores the late done_pr of reported run as its result and gates it again.
func takeReportTx(ctx context.Context, tx *store.Tx, task model.Task, run model.Run, detail string) error {
	late, err := tx.LastTaskEvent(ctx, task.ID, model.EventLateResult)
	if err != nil {
		return fmt.Errorf("%w: run %s of task %q has no late result; resume it", ErrNotWaiting, run.ID, task.ID)
	}
	reported, err := tx.LastTaskEvent(ctx, task.ID, model.EventResultReported)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	pr, perr := strconv.Atoi(late.Attrs[model.AttrPR])
	if late.RunID != run.ID || (err == nil && reported.RunID == run.ID && reported.Seq > late.Seq) ||
		model.ResultKind(late.Detail) != model.ResultDonePR || perr != nil || pr < 1 {
		return fmt.Errorf("%w: run %s of task %q has no late done_pr after its report; resume it", ErrNotWaiting,
			run.ID, task.ID)
	}
	if err := tx.SetRunResult(ctx, run.ID, model.Result{Kind: model.ResultDonePR, PR: pr}); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateRetried, Project: task.Project, TaskID: task.ID,
		RunID: run.ID, Detail: detail})
	return err
}

// regateTx gates the done_pr reported run holds again; a gating task moves back to running first.
func regateTx(ctx context.Context, tx *store.Tx, task model.Task, run model.Run, detail string) error {
	if !reportedPR(run) {
		return fmt.Errorf("%w: run %s of task %q reported no PR; resume it", ErrNotWaiting, run.ID, task.ID)
	}
	if task.State != model.TaskRunning {
		if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, detail); err != nil {
			return err
		}
	}
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateRetried, Project: task.Project, TaskID: task.ID,
		RunID: run.ID, Detail: detail})
	return err
}
