package owner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	// ScopeWidenedByFanind starts the scope_widened detail of fanind's own widening; the added files follow
	// (SCENARIOS SC-4).
	ScopeWidenedByFanind = "allowed_paths widened by fanind: "
	// autoWidenQuestion is the question of the decision fanind records for its widening: the task and the files.
	autoWidenQuestion = "widen the allowed_paths of %s by %s?"
	// autoWidenWhy leads the reason of that decision.
	autoWidenWhy = "no protected path and no other started task's scope: "
	// autoWidenCompanionWhy leads that reason when another started task holds files too: each with its rule (SC-37).
	autoWidenCompanionWhy = "no protected path; companions of the task's own change another started task holds: %s: "
	// autoWidenWaitWhy ends that reason when never-started tasks held the files: they and the widened task.
	autoWidenWaitWhy = "; %s, never started, now wait on %s"
)

// AutoWiden is one widening fanind weighs on its own (SCENARIOS SC-4, SC-5).
type AutoWiden struct {
	Task model.TaskID
	// RunID is the run the widening serves; the decision carries it.
	RunID model.RunID
	// Paths are the files to add.
	Paths []string
	// GuardPaths are the project's quality.guard_paths.
	GuardPaths []string
	// Enabled is the project's scope_auto_widen.
	Enabled bool
	// Shared are the project's scope_shared_paths, never widened into (SCENARIOS SC-35).
	Shared []string
	// Why names what asked for the widening, for the event and the decision.
	Why string
	// Question, when set, is the open scope question the widening answers.
	Question *model.OwnerQuestion
	// Companions, when set, lets files another started task holds pass by a rule; AutoWidenTx adds the blockers of
	// the newest review of PR (SCENARIOS SC-37, SC-38).
	Companions *scope.CompanionFacts
	// PR is the task's own PR, 0 for none.
	PR int
}

// AutoWidenTx applies scope.CheckWiden to w and returns the failed rule without a write; when the rule passes it
// widens like WidenScope, logs scope_widened by fanind, counts the files against scope.MaxSelfWidened in this
// fix round, records one decision taken by fanind and answers w.Question with the widen option (SCENARIOS SC-4, SC-5,
// SC-39). A holder of a companion keeps its scope and gains no after (SC-37). Paths the task already owns pass
// with nothing but that answer.
func AutoWidenTx(ctx context.Context, tx *store.Tx, w AutoWiden) (scope.Refusal, error) {
	task, err := tx.Task(ctx, w.Task)
	if err != nil {
		return "", err
	}
	if task.State.Terminal() {
		return "", fmt.Errorf("%w: task %q is %s; only a live task takes a wider scope", ErrScopeClosed, w.Task,
			task.State)
	}
	added := scope.Added(task.AllowedPaths, w.Paths)
	if len(w.Paths) > 0 && len(added) == 0 {
		return "", answerWiden(ctx, tx, w.Question)
	}
	others, waiting, err := scopeHolders(ctx, tx, task, w.Paths, w.Question != nil)
	if err != nil {
		return "", err
	}
	since, err := roundStart(ctx, tx, task.ID)
	if err != nil {
		return "", err
	}
	n, err := tx.SelfWidened(ctx, task.ID, since)
	if err != nil {
		return "", err
	}
	facts := scope.WidenFacts{Paths: w.Paths, Allowed: task.AllowedPaths, SelfWidened: n, GuardPaths: w.GuardPaths,
		Others: others, Enabled: w.Enabled, Question: w.Question != nil, Shared: w.Shared}
	if facts.Companions, err = withBlockers(ctx, tx, task, w); err != nil {
		return "", err
	}
	if r := scope.CheckWiden(facts); r != "" {
		return r, nil
	}
	if err := widenTx(ctx, tx, task.ID, added, ScopeWidenedByFanind, w.Why, model.ActorFanind,
		func(string) []string { return w.GuardPaths }); err != nil {
		return "", err
	}
	if err := tx.AddSelfWidened(ctx, task.ID, added); err != nil {
		return "", err
	}
	why := autoWidenWhy + w.Why
	if taken := facts.TakenCompanions(); len(taken) > 0 {
		why = fmt.Sprintf(autoWidenCompanionWhy, companionList(taken)) + w.Why
	}
	if len(waiting) > 0 {
		if err := waitOn(ctx, tx, waiting, task.ID); err != nil {
			return "", err
		}
		why += fmt.Sprintf(autoWidenWaitWhy, joinIDs(waiting, ", "), task.ID)
	}
	files := strings.Join(w.Paths, ", ")
	if _, err := tx.AddDecision(ctx, model.Decision{TaskID: task.ID, RunID: w.RunID,
		Question: fmt.Sprintf(autoWidenQuestion, task.ID, files),
		Options:  []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}, Chosen: 0,
		Why: why, DecidedBy: model.ActorFanind}); err != nil {
		return "", err
	}
	return "", answerWiden(ctx, tx, w.Question)
}

// answerWiden answers q, if any, with the widen option as fanin and resumes its task.
func answerWiden(ctx context.Context, tx *store.Tx, q *model.OwnerQuestion) error {
	if q == nil {
		return nil
	}
	if err := tx.AnswerQuestion(ctx, q.ID, model.ScopeWiden, model.AnsweredByFanin); err != nil {
		return err
	}
	return resumeTask(ctx, tx, *q)
}

// scopeHolders splits the allowed_paths of task's other open tasks: those of a task that holds a file of paths
// (on a question, one that overlaps a path, as scope.CheckWiden weighs it) and never started (queued or backlog,
// no run, no branch or PR, not one task waits on) are left out of the returned scopes and listed as waiting
// instead (SCENARIOS SC-29, SC-31).
func scopeHolders(ctx context.Context, tx *store.Tx, task model.Task, paths []string, question bool) ([][]string,
	[]model.TaskID, error) {
	tasks, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return nil, nil, err
	}
	var others [][]string
	var waiting []model.TaskID
	for _, t := range tasks {
		if t.ID == task.ID || t.State.Terminal() || len(t.AllowedPaths) == 0 {
			continue
		}
		if holds(t.AllowedPaths, paths, question) {
			idle, err := idleHolder(ctx, tx, t, task)
			if err != nil {
				return nil, nil, err
			}
			if idle {
				waiting = append(waiting, t.ID)
				continue
			}
		}
		others = append(others, t.AllowedPaths)
	}
	return others, waiting, nil
}

// holds reports whether allowed holds a file of paths, or on a question overlaps a path of it.
func holds(allowed, paths []string, question bool) bool {
	if question {
		return slices.ContainsFunc(allowed, func(a string) bool {
			return slices.ContainsFunc(paths, func(p string) bool { return scope.Overlaps(a, p) })
		})
	}
	return len(scope.Inside(allowed, paths)) > 0
}

// idleHolder reports whether holder is queued or in the backlog with no run, no branch and no PR, and task does
// not wait on it.
func idleHolder(ctx context.Context, tx *store.Tx, holder, task model.Task) (bool, error) {
	if holder.State != model.TaskQueued && holder.State != model.TaskBacklog || holder.Branch != "" ||
		holder.PR > 0 || slices.Contains(task.After, holder.ID) {
		return false, nil
	}
	runs, err := tx.Runs(ctx, holder.ID)
	if err != nil {
		return false, err
	}
	return len(runs) == 0, nil
}

// waitOn adds an after on id to each task of ids that lacks one.
func waitOn(ctx context.Context, tx *store.Tx, ids []model.TaskID, id model.TaskID) error {
	for _, h := range ids {
		t, err := tx.Task(ctx, h)
		if err != nil {
			return err
		}
		if slices.Contains(t.After, id) {
			continue
		}
		if err := tx.SetTaskAfter(ctx, h, append(slices.Clone(t.After), id)); err != nil {
			return err
		}
	}
	return nil
}
