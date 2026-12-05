package report

import (
	"context"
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
