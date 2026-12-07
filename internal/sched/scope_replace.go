package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	// ScopeReplacedReason starts the cancel reason of a task fanind replaced; the owning tasks follow (SCENARIOS SC-14).
	ScopeReplacedReason = "scope owned by "
	// scopeReplacedAnswer closes the scope question of a replaced task: the replacement and the owning tasks.
	scopeReplacedAnswer = "replaced by %s: scope owned by %s"
	// scopeReplacedLine is the line the replacement's prompt gains: the original, its files and the owning tasks.
	scopeReplacedLine = "\n\nReplaces %s, which needed %s while %s held them; this task starts after them."
	// scopeReplacedQuestion is the question of the decision fanind records for a replacement.
	scopeReplacedQuestion = "replace %s by a task after %s, since %s belong to their allowed_paths?"
	// scopeReplacedWhy is the reason of that decision.
	scopeReplacedWhy = "every file is in the scope of another open task and the task has no PR, no pushed branch, " +
		"no high priority and no protected label"
)

// replaceProtectedLabels keep a task with any of them from being replaced by fanind (SCENARIOS SC-15).
var replaceProtectedLabels = []string{"release", "secrets", "deletion", "deploy"}

// errKeepOwner rolls back a replacement that a rule refuses, so the owner keeps the question.
var errKeepOwner = errors.New("sched: replacement refused")

// deniedEditPaths are the globs of the worker deny list's Edit rules.
func deniedEditPaths() []string {
	var out []string
	for _, d := range deniedClaude {
		if g, ok := strings.CutPrefix(d, "Edit("); ok {
			out = append(out, strings.TrimSuffix(g, ")"))
		}
	}
	return out
}

// replaceOwned queues a replacement of run's task after the open tasks whose allowed_paths hold every file, cancels
// the task with it and closes q as answered by fanin, all in one transaction; "" means a rule kept the task and
// nothing was written (SCENARIOS SC-14, SC-15, SC-16).
func (s *Scheduler) replaceOwned(ctx context.Context, p config.Project, run model.Run, files []string,
	q *model.OwnerQuestion) (model.TaskID, error) {
	var guard []string
	if p.Quality != nil {
		guard = p.Quality.GuardPaths
	}
	var repl model.TaskID
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil {
			return err
		}
		runs, err := tx.Runs(ctx, task.ID)
		if err != nil {
			return err
		}
		tasks, err := tx.ProjectTasks(ctx, task.Project)
		if err != nil {
			return err
		}
		owners, ok := replaceable(task, runs, tasks, files, guard)
		if !ok {
			return errKeepOwner
		}
		allowed, err := scope.Merge(task.AllowedPaths, scope.Added(task.AllowedPaths, files), guard)
		if err != nil {
			return errKeepOwner
		}
		ids := joinTaskIDs(owners)
		repl, err = intake.Queue(ctx, tx, s.d.Config, intake.TaskRequest{Project: task.Project,
			Task:  task.Prompt + fmt.Sprintf(scopeReplacedLine, task.ID, strings.Join(files, ", "), ids),
			Model: task.OwnerModel, Worker: task.WorkerKind, After: owners, AllowedPaths: allowed,
			Priority: task.Priority, Labels: task.Labels, Milestone: task.Milestone, Size: task.Size})
		if err != nil {
			return err
		}
		if _, err := tx.AddDecision(ctx, model.Decision{TaskID: task.ID, RunID: run.ID,
			Question: fmt.Sprintf(scopeReplacedQuestion, task.ID, ids, strings.Join(files, ", ")),
			Options:  []model.Option{{Label: string(repl)}, {Label: model.ScopeLeave}}, Chosen: 0,
			Why: scopeReplacedWhy, DecidedBy: model.ActorFanind}); err != nil {
			return err
		}
		if q != nil {
			if err := tx.AnswerQuestion(ctx, q.ID, fmt.Sprintf(scopeReplacedAnswer, repl, ids),
				model.AnsweredByFanin); err != nil {
				return err
			}
		}
		return owner.CancelReplacedTx(ctx, tx, task.ID, repl, ScopeReplacedReason+ids)
	})
	switch {
	case err == nil:
		return repl, nil
	case errors.Is(err, errKeepOwner), errors.Is(err, intake.ErrInvalid), errors.Is(err, owner.ErrBadReplacement):
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: scope replacement refused", "err", err)
		return "", nil
	}
	return "", fmt.Errorf("sched: replace %s for files %v: %w", run.TaskID, files, err)
}

// replaceable returns the open tasks of tasks whose allowed_paths hold files, when every file has one, none is a
// guarded path and task has no PR, no pushed branch, no high priority and no protected label.
func replaceable(task model.Task, runs []model.Run, tasks []model.Task, files, guard []string) ([]model.TaskID,
	bool) {
	if task.State.Terminal() || task.Shape != model.ShapePR || task.Priority == model.PriorityHigh ||
		task.Branch != "" || task.PR > 0 ||
		slices.ContainsFunc(task.Labels, func(l string) bool { return slices.Contains(replaceProtectedLabels, l) }) {
		return nil, false
	}
	for _, r := range runs {
		if res := r.Result; res != nil && (res.PR > 0 || res.Kind == model.ResultPushed || res.Kind == model.ResultDonePR) {
			return nil, false
		}
	}
	for _, g := range [][]string{guard, scope.WorkflowDirs, deniedEditPaths()} {
		if len(scope.Inside(g, files)) > 0 {
			return nil, false
		}
	}
	var owners []model.TaskID
	for _, f := range files {
		held := false
		for _, t := range tasks {
			if t.ID == task.ID || t.State.Terminal() || len(scope.Inside(t.AllowedPaths, []string{f})) == 0 {
				continue
			}
			held = true
			if !slices.Contains(owners, t.ID) {
				owners = append(owners, t.ID)
			}
		}
		if !held {
			return nil, false
		}
	}
	return owners, len(owners) > 0
}

// joinTaskIDs joins ids with ", ".
func joinTaskIDs(ids []model.TaskID) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return strings.Join(out, ", ")
}
