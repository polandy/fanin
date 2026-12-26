package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// recordNudge counts the nudge with count and o's effort, begins its phase and appends worker_nudged in tx.
func recordNudge(ctx context.Context, tx *store.Tx, p config.Project, run model.Run, name prompt.Name,
	kind model.NudgeKind, count func(*model.Budget), o nudgePlan) error {
	cur, err := tx.Run(ctx, run.ID)
	if err != nil {
		return err
	}
	before := cur.Budget.FixRounds
	if count != nil {
		count(&cur.Budget)
	}
	if o.effort != "" {
		cur.Budget.Effort = o.effort
	}
	if count != nil || o.effort != "" {
		if err := tx.SetRunCounts(ctx, run.ID, cur.Budget); err != nil {
			return err
		}
	}
	phase, label := nudgePhase(name, before, cur.Budget.FixRounds, cur.Budget.Effort)
	if err := tx.BeginPhase(ctx, run.ID, phase, label); err != nil {
		return err
	}
	if err := o.record(ctx, tx, p, run); err != nil {
		return err
	}
	attrs := model.Attrs{model.AttrKind: string(kind)}
	if o.head != "" {
		attrs[model.AttrHead] = o.head
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: p.Name, TaskID: run.TaskID,
		RunID: run.ID, Detail: string(name), Attrs: attrs})
	return err
}

// withFailLog is text rendered again with the failed CI log failLog reads, or text when there is none.
func withFailLog(ctx context.Context, name prompt.Name, v prompt.Vars, failLog logReader, text string) string {
	if failLog == nil {
		return text
	}
	if tail := failLog(ctx); tail != (failText{}) {
		v.Log, v.Lint = tail.Log, tail.Lint
		if withLog, rerr := prompt.Render(name, v); rerr == nil {
			return withLog
		}
	}
	return text
}

// ownerMove is a move of a run's task to state with detail and attrs; keep leaves a paused task's run alone.
type ownerMove struct {
	state  model.TaskState
	attrs  model.Attrs
	detail string
	keep   bool
}

// moveTask moves run's task as m says in tx and disarms timers; a pause without keep also ends the run.
func moveTask(ctx context.Context, tx *store.Tx, run model.Run, m ownerMove, timers []store.Timer) error {
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil {
		return err
	}
	if err := task.State.CanTransition(m.state); err != nil {
		return err
	}
	if err := tx.SetTaskStateAttrs(ctx, run.TaskID, m.state, m.detail, m.attrs); err != nil {
		return err
	}
	if m.state == model.TaskPaused && !m.keep {
		if err := endRun(ctx, tx, run.ID, m.detail); err != nil {
			return err
		}
	}
	return disarm(ctx, tx, timers)
}
