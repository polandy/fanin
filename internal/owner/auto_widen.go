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
	// autoWidenGlobLead leads that reason when only globs of other started tasks cover files; autoWidenGlobWhy ends it
	// with those files (SC-41).
	autoWidenGlobLead = "no protected path: "
	autoWidenGlobWhy  = "; only a glob of another started task covers %s, and its branch has not changed them"
	// widenRefusedWhy ends the auto_refused detail of a refused scope question: the rule.
	widenRefusedWhy = "stays with the owner, since fanind may not widen: %s"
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
	// Fenced refuses the widening: a learn or webhook task under scope_mode advise (SCENARIOS SC-61).
	Fenced bool
	// Shared are the project's scope_shared_paths, never widened into (SCENARIOS SC-35).
	Shared []string
	// Why names what asked for the widening, for the event and the decision.
	Why string
	// Question, when set, is the open scope question the widening answers.
	Question *model.OwnerQuestion
	// Companions, when set, lets files another started task holds pass by a rule; AutoWidenTx adds the blockers of
	// the newest review of PR (SCENARIOS SC-37, SC-38).
	Companions *scope.CompanionFacts
	// Diffs, when set, are the files the branch of each other started task changed: such a task holds an exact file
	// only when it names or changed it, and one missing here is unreadable (SCENARIOS SC-41 to SC-44).
	Diffs map[model.TaskID][]string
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
	holders, err := scopeHolders(ctx, tx, task, w)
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
		Others: holders.others, Started: holders.started, Enabled: w.Enabled, Fenced: w.Fenced, Question: w.Question != nil, Shared: w.Shared}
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
	if len(holders.waiting) > 0 {
		if err := waitOn(ctx, tx, holders.waiting, task.ID); err != nil {
			return "", err
		}
	}
	files := strings.Join(w.Paths, ", ")
	if _, err := tx.AddDecision(ctx, model.Decision{TaskID: task.ID, RunID: w.RunID,
		Question: fmt.Sprintf(autoWidenQuestion, task.ID, files),
		Options:  []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}, Chosen: 0,
		Why: widenWhy(facts, w.Why, holders.waiting, task.ID), DecidedBy: model.ActorFanind}); err != nil {
		return "", err
	}
	return "", answerWiden(ctx, tx, w.Question)
}

// widenWhy is the reason of the decision on a widening of task id asked for by why.
func widenWhy(facts scope.WidenFacts, why string, waiting []model.TaskID, id model.TaskID) string {
	taken, globbed := facts.TakenCompanions(), facts.GlobOnly()
	lead := autoWidenWhy
	switch {
	case len(taken) > 0:
		lead = fmt.Sprintf(autoWidenCompanionWhy, companionList(taken))
	case len(globbed) > 0:
		lead = autoWidenGlobLead
	}
	out := lead + why
	if len(globbed) > 0 {
		out += fmt.Sprintf(autoWidenGlobWhy, strings.Join(globbed, ", "))
	}
	if len(waiting) > 0 {
		out += fmt.Sprintf(autoWidenWaitWhy, joinIDs(waiting, ", "), id)
	}
	return out
}

// RefuseWidenTx records that rule kept fanind from answering the worker's scope question q (SCENARIOS SC-46).
func RefuseWidenTx(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, rule scope.Refusal) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoRefused, Project: q.Project, TaskID: q.TaskID,
		RunID: q.RunID, Detail: fmt.Sprintf(AutoRefusedDetail, q.TaskID, q.ID, fmt.Sprintf(widenRefusedWhy, rule)),
		Attrs: model.Attrs{model.AttrRule: string(rule), model.AttrQuestion: q.ID}})
	return err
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

// otherHolders are the project's other open tasks as a widening weighs them.
type otherHolders struct {
	// others are the allowed_paths of the tasks that hold all these cover.
	others [][]string
	// started are the started tasks weighed by their branch diff.
	started []scope.StartedHolder
	// waiting are the never-started holders, which refuse nothing and wait on the widened task instead.
	waiting []model.TaskID
}

// scopeHolders sorts task's other open tasks for w. One that holds a file of w.Paths (on a question, one that overlaps
// a path, as scope.CheckWiden weighs it) and never started (queued or backlog, no run, no branch or PR, not one task
// waits on) is waiting (SCENARIOS SC-29, SC-31); a started one is weighed by its diff when w has the diffs and names
// exact files only (SC-41).
func scopeHolders(ctx context.Context, tx *store.Tx, task model.Task, w AutoWiden) (otherHolders, error) {
	tasks, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return otherHolders{}, err
	}
	byDiff := w.Diffs != nil && !slices.ContainsFunc(w.Paths, func(p string) bool { return !scope.ExactFile(p) })
	var out otherHolders
	for _, t := range tasks {
		if t.ID == task.ID || t.State.Terminal() || len(t.AllowedPaths) == 0 {
			continue
		}
		if holds(t.AllowedPaths, w.Paths, w.Question != nil) {
			runs, err := tx.Runs(ctx, t.ID)
			if err != nil {
				return otherHolders{}, err
			}
			started := HolderStarted(t, runs)
			if !started && idleHolder(t, task) {
				out.waiting = append(out.waiting, t.ID)
				continue
			}
			if started && byDiff {
				changed, ok := w.Diffs[t.ID]
				out.started = append(out.started, scope.StartedHolder{Allowed: t.AllowedPaths, Changed: changed, Unread: !ok})
				continue
			}
		}
		out.others = append(out.others, t.AllowedPaths)
	}
	return out, nil
}

// HolderStarted reports whether t, with its runs, has a run, a branch or a PR.
func HolderStarted(t model.Task, runs []model.Run) bool {
	return len(runs) > 0 || t.Branch != "" || t.PR > 0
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

// idleHolder reports whether the never-started holder is queued or in the backlog and task does not wait on it.
func idleHolder(holder, task model.Task) bool {
	return (holder.State == model.TaskQueued || holder.State == model.TaskBacklog) &&
		!slices.Contains(task.After, holder.ID)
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
