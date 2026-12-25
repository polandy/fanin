package report

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// refuseCommit fails for a run whose worker kind opens its own PR; the worker sees the message.
func (s *Service) refuseCommit(ctx context.Context, tx *store.Tx, run model.Run) error {
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil {
		return err
	}
	kind, ok := s.commits(task)
	if ok {
		return nil
	}
	s.log.WarnContext(ctx, "report: committed refused", "task_id", string(run.TaskID), "run_id", string(run.ID),
		"project", task.Project, "kind", kind)
	return fmt.Errorf("%w: a %s worker does not commit without a PR; keep working, wait for your verify, push the "+
		"branch, open the PR and report %s with its number", ErrCommitRefused, kind, model.ResultDonePR)
}

// pushedToPR turns pushed into done_pr for the PR the run reported before or its task continues; else res stays.
func (s *Service) pushedToPR(ctx context.Context, tx *store.Tx, run model.Run, res model.Result) (model.Result,
	error) {
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil || task.Shape != model.ShapePR {
		return res, err
	}
	pr := task.PR
	if run.Result != nil && run.Result.Kind == model.ResultDonePR && run.Result.PR > 0 {
		pr = run.Result.PR
	}
	if pr == 0 {
		return res, nil
	}
	s.log.InfoContext(ctx, "report: pushed to a known PR, recorded as done_pr", "task_id", string(run.TaskID),
		"run_id", string(run.ID), "project", task.Project, "pr", pr)
	res.Kind, res.PR = model.ResultDonePR, pr
	return res, nil
}

// droppedDetail is the detail of the progress event that notes a dropped report.
const droppedDetail = "a report was not stored"

// dropped returns cause, why res was not stored, once the store notes the drop: one progress event per run of an open
// task, none for a repeat of the stored result or a malformed report that names no PR or branch (SCENARIOS AW-54, SC-54).
// A note that cannot be kept is the error instead.
func (s *Service) dropped(ctx context.Context, id model.RunID, token string, res model.Result, cause error) error {
	if errors.Is(cause, model.ErrInvalidResult) && res.PR <= 0 && res.Branch == "" {
		return cause
	}
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, err := tx.Run(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil || token == "" || !run.Token.Equal(token) {
			return err
		}
		if run.Result != nil && repeats(res, *run.Result) {
			return nil
		}
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil || task.State.Terminal() {
			return err
		}
		return noteDrop(ctx, tx, task, id)
	})
	if err != nil {
		return fmt.Errorf("report: note the dropped %s of run %q: %w; report it again", res.Kind, id, errors.Join(err, cause))
	}
	return cause
}

// noteDrop appends the drop note of run id of task unless there is one.
func noteDrop(ctx context.Context, tx *store.Tx, task model.Task, id model.RunID) error {
	events, err := tx.TaskEventsOfType(ctx, task.ID, model.EventProgress)
	if err != nil {
		return err
	}
	for _, ev := range events {
		if ev.RunID == id && ev.Attrs[model.AttrReportDropped] != "" {
			return nil
		}
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: task.Project, TaskID: task.ID,
		RunID: id, Detail: droppedDetail, Attrs: model.Attrs{model.AttrReportDropped: model.AttrTrue}})
	return err
}

// repeats reports whether res names no PR or branch that the stored result does not.
func repeats(res, stored model.Result) bool {
	return res.Kind == stored.Kind && res.PR == stored.PR && (res.Branch == "" || res.Branch == stored.Branch)
}
