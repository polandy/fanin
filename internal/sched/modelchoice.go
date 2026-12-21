package sched

import (
	"cmp"
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ReviewNotReadyEscalation is how many not-ready reviews of one run move its task up the model ladder (MC-10).
const ReviewNotReadyEscalation = 2

// chooseModel applies the project's model rules to task; a choice stored on the task is kept (MC-1, MC-5). A task
// on a model ladder takes the rung of its stored level instead, unless the owner named its model (MC-9).
func (s *Scheduler) chooseModel(p config.Project, task model.Task, picked string) (config.ModelChoice, error) {
	owner := task.OwnerModel
	keep := task.ChosenModel != "" && (owner != "" || len(s.d.Config.ModelLadder(p)) == 0)
	if keep {
		owner = task.ChosenModel
	}
	got, err := s.d.Config.ChooseModel(p, config.ModelFacts{Shape: string(task.Shape), Owner: owner, Picked: picked,
		Upgrade: task.Upgrade, Labels: task.Labels, Paths: task.AllowedPaths, Level: task.ModelLevel})
	if err == nil && keep {
		got.Rule = task.ModelRule
	}
	return got, err
}

// escalate moves the task of run one rung up its model ladder before run is handed over, so the next run starts on
// the next model; it reports whether it did. A task the owner pinned with --model, one at the top of its ladder or
// one without a run left keeps its model and takes the path it took before (SCENARIOS MC-9 to MC-11).
func escalate(ctx context.Context, d *Deps, p config.Project, run model.Run, why model.EscalationReason) (bool, error) {
	task, err := d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.OwnerModel != "" {
		return false, nil
	}
	wp := p
	wp.WorkerKind = cmp.Or(task.WorkerKind, p.WorkerKind)
	ladder := d.Config.ModelLadder(wp)
	level := task.ModelLevel + 1
	if level >= len(ladder) {
		return false, nil
	}
	runs, err := d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if len(runs) >= p.Budgets.MaxRunsPerTask {
		return false, nil
	}
	from, to := ladder[min(task.ModelLevel, len(ladder)-1)], ladder[level]
	raised := false
	err = d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if raised, err = tx.RaiseTaskModelLevel(ctx, task.ID, level, to); err != nil || !raised {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventModelEscalated, Project: p.Name, TaskID: task.ID,
			RunID: run.ID, Detail: model.DescribeEscalation(from, to, level, why),
			Attrs: model.Attrs{model.AttrFrom: from, model.AttrTo: to, model.AttrReason: string(why),
				model.AttrModelLevel: strconv.Itoa(level)}})
		return err
	})
	if err != nil {
		return false, fmt.Errorf("sched: escalate the model of task %s to %s: %w", task.ID, to, err)
	}
	if raised {
		d.Log.InfoContext(ctx, "sched: model escalated", "project", p.Name, "task_id", task.ID, "run_id", run.ID,
			"from", from, "to", to, "level", level, "reason", why)
	}
	return raised, nil
}
