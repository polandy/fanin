package owner

import (
	"context"
	"fmt"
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
	autoWidenWhy = "exact files outside every guard path, workflow directory and other open task's scope: "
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
	// Why names what asked for the widening, for the event and the decision.
	Why string
	// Question, when set, is the open scope question the widening answers.
	Question *model.OwnerQuestion
}

// AutoWidenTx applies scope.CheckWiden to w and returns the failed rule without a write; when the rule passes it
// widens like WidenScope, logs scope_widened by fanind, counts the files against scope.MaxSelfWidened, records one
// decision taken by fanind and answers w.Question with the widen option (SCENARIOS SC-4, SC-5).
func AutoWidenTx(ctx context.Context, tx *store.Tx, w AutoWiden) (scope.Refusal, error) {
	task, err := tx.Task(ctx, w.Task)
	if err != nil {
		return "", err
	}
	if task.State.Terminal() {
		return "", fmt.Errorf("%w: task %q is %s; only a live task takes a wider scope", ErrScopeClosed, w.Task,
			task.State)
	}
	tasks, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return "", err
	}
	var others [][]string
	for _, t := range tasks {
		if t.ID != task.ID && !t.State.Terminal() && len(t.AllowedPaths) > 0 {
			others = append(others, t.AllowedPaths)
		}
	}
	n, err := tx.SelfWidened(ctx, task.ID)
	if err != nil {
		return "", err
	}
	if r := scope.CheckWiden(scope.WidenFacts{Paths: w.Paths, Allowed: task.AllowedPaths, SelfWidened: n,
		GuardPaths: w.GuardPaths, Others: others, Enabled: w.Enabled}); r != "" {
		return r, nil
	}
	added := scope.Added(task.AllowedPaths, w.Paths)
	if err := widenTx(ctx, tx, task.ID, added, ScopeWidenedByFanind, w.Why, model.ActorFanind,
		func(string) []string { return w.GuardPaths }); err != nil {
		return "", err
	}
	if err := tx.AddSelfWidened(ctx, task.ID, added); err != nil {
		return "", err
	}
	files := strings.Join(w.Paths, ", ")
	if _, err := tx.AddDecision(ctx, model.Decision{TaskID: task.ID, RunID: w.RunID,
		Question: fmt.Sprintf(autoWidenQuestion, task.ID, files),
		Options:  []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}, Chosen: 0,
		Why: autoWidenWhy + w.Why, DecidedBy: model.ActorFanind}); err != nil {
		return "", err
	}
	if w.Question == nil {
		return "", nil
	}
	if err := tx.AnswerQuestion(ctx, w.Question.ID, model.ScopeWiden, model.AnsweredByFanin); err != nil {
		return "", err
	}
	return "", resumeTask(ctx, tx, *w.Question)
}
