package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Errors of WidenScope; the API maps them to status codes.
var (
	// ErrNoGlobs is a scope widening without a glob.
	ErrNoGlobs = errors.New("owner: no globs to add")
	// ErrScopeClosed is a scope widening of a task that is done, merged or canceled.
	ErrScopeClosed = errors.New("owner: task scope is closed")
)

const (
	// ScopeWidenedDetail starts the scope_widened detail; the added globs follow (see SCENARIOS SC-3).
	ScopeWidenedDetail = "allowed_paths widened by the owner: "
	// noNewGlobs is the scope_widened detail of a widening whose globs the task already had.
	noNewGlobs = "no new globs"
)

// SetGuardPaths sets the lookup of a project's quality.guard_paths that scope compaction keeps clear of; call it
// before serving.
func (s *Service) SetGuardPaths(f func(project string) []string) { s.guardPaths = f }

// widenAt widens the task by q's paths and returns its new revision when it still is at rev, else rev, so the
// resume sees a task that moved on meanwhile (SCENARIOS SC-6).
func (s *Service) widenAt(ctx context.Context, tx *store.Tx, task model.TaskID, q model.OwnerQuestion,
	rev int64) (int64, error) {
	before, err := tx.Task(ctx, task)
	if err != nil {
		return 0, err
	}
	if err := widenScopeTx(ctx, tx, task, q.WidenPaths, answeredDetail+" question "+q.ID, s.guardsOf); err != nil {
		return 0, err
	}
	if before.Revision != rev {
		return rev, nil
	}
	after, err := tx.Task(ctx, task)
	if err != nil {
		return 0, err
	}
	return after.Revision, nil
}

// guardFor returns the guard paths of a project; nil means none.
type guardFor func(project string) []string

func (s *Service) guardsOf(project string) []string {
	if s.guardPaths == nil {
		return nil
	}
	return s.guardPaths(project)
}

// WidenScope adds globs to the allowed_paths of the live task id and logs scope_widened; a list over the cap is
// compacted by scope.Merge, then checked by scope.Validate. An open scope question whose paths the widening
// covers is closed and its task resumes; the scheduler then posts fanin/scope again on the task's PR head (see
// SCENARIOS SC-3, SC-10, SC-12).
func (s *Service) WidenScope(ctx context.Context, id model.TaskID, globs []string, reason string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := widenTx(ctx, tx, id, globs, ScopeWidenedDetail, strings.TrimSpace(reason), "", s.guardsOf); err != nil {
			return err
		}
		if err := closeCoveredScopeQuestions(ctx, tx, id); err != nil {
			return err
		}
		return interveneTask(ctx, tx, id, model.InterventionTaskScopeAdd)
	}); err != nil {
		return fmt.Errorf("owner: widen the scope of task %q: %w", id, err)
	}
	return nil
}

func widenScopeTx(ctx context.Context, tx *store.Tx, id model.TaskID, globs []string, reason string,
	guards guardFor) error {
	return widenTx(ctx, tx, id, globs, ScopeWidenedDetail, reason, "", guards)
}

// closeCoveredScopeQuestions answers every open scope question of task id whose paths the task's scope holds with
// the widen option, as fanin's own close, and resumes the task (SCENARIOS SC-12).
func closeCoveredScopeQuestions(ctx context.Context, tx *store.Tx, id model.TaskID) error {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	qs, err := tx.OpenTaskQuestions(ctx, id)
	if err != nil {
		return err
	}
	for _, q := range qs {
		if q.Kind != model.QuestionScope || len(scope.Outside(task.AllowedPaths, q.WidenPaths)) > 0 {
			continue
		}
		if err := tx.AnswerQuestion(ctx, q.ID, model.ScopeWiden, model.AnsweredByFanin); err != nil {
			return err
		}
		if err := resumeTask(ctx, tx, q); err != nil {
			return err
		}
	}
	return nil
}

// OnlyScope reports whether q asks for nothing but files outside allowed_paths; one with an owner-only class asks for
// more (SCENARIOS SC-60).
func OnlyScope(q model.OwnerQuestion) bool {
	return q.Cause == model.StopScope || q.Kind == model.QuestionScope && !faninmcp.IsNonRoutine(string(q.Cause))
}

// SupersedeScopeTx closes every open scope question of task id with model.ScopeHinted, as fanin's own close, and
// resumes the task; one on a file that stays held, such as one of the project's shared paths, stays open
// (SCENARIOS SC-60, SC-65).
func SupersedeScopeTx(ctx context.Context, tx *store.Tx, id model.TaskID, shared ...string) error {
	qs, err := tx.OpenTaskQuestions(ctx, id)
	if err != nil {
		return err
	}
	for _, q := range qs {
		if !OnlyScope(q) || len(scope.Held(shared, q.WidenPaths)) > 0 {
			continue
		}
		if err := tx.AnswerQuestion(ctx, q.ID, model.ScopeHinted, model.AnsweredByFanin); err != nil {
			return err
		}
		if err := resumeTask(ctx, tx, q); err != nil {
			return err
		}
	}
	return nil
}

// widenTx is the widening of widenScopeTx with the detail's lead and the event's actor; an empty actor is the
// context's.
func widenTx(ctx context.Context, tx *store.Tx, id model.TaskID, globs []string, lead, reason, actor string,
	guards guardFor) error {
	if len(globs) == 0 {
		return fmt.Errorf("%w: pass --add with a repo-relative path or glob such as docs/dev/", ErrNoGlobs)
	}
	if err := scope.Validate(globs); err != nil {
		return err
	}
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if task.State.Terminal() {
		return fmt.Errorf("%w: task %q is %s; only a live task takes a wider scope", ErrScopeClosed, id, task.State)
	}
	var guard []string
	if guards != nil {
		guard = guards(task.Project)
	}
	widened, err := scope.Merge(task.AllowedPaths, globs, guard)
	if err != nil {
		return err
	}
	added := slices.DeleteFunc(slices.Clone(widened), func(p string) bool { return slices.Contains(task.AllowedPaths, p) })
	if len(added) > 0 {
		if err := tx.SetTaskAllowedPaths(ctx, id, widened); err != nil {
			return err
		}
	}
	detail := lead + noNewGlobs
	if len(added) > 0 {
		detail = lead + strings.Join(added, ", ")
	}
	if reason != "" {
		detail += ": " + reason
	}
	ev := model.Event{Type: model.EventScopeWidened, Project: task.Project, TaskID: id, Detail: detail, Actor: actor}
	if run, err := tx.LatestRun(ctx, id); err == nil {
		ev.RunID = run.ID
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	_, err = tx.AppendEvent(ctx, ev)
	return err
}

// scopeQuestionPaths refuses a scope question whose paths scope.Validate would refuse on the widening.
func scopeQuestionPaths(q model.OwnerQuestion) error {
	if q.Kind != model.QuestionScope {
		return nil
	}
	if err := scope.Validate(q.WidenPaths); err != nil {
		return fmt.Errorf("%w: %w; name valid globs for the widen option", model.ErrInvalidQuestion, err)
	}
	return nil
}

// boundScopeAnswer finds the task's answered scope question that covers every path of scope question q; its
// non-widening answer stands, so q is not asked again (SCENARIOS SC-28). An unreadable store is an error.
func (s *Service) boundScopeAnswer(ctx context.Context, q model.OwnerQuestion) (model.OwnerQuestion, bool, error) {
	if q.Kind != model.QuestionScope {
		return model.OwnerQuestion{}, false, nil
	}
	qs, err := s.store.TaskQuestions(ctx, q.TaskID)
	if err != nil {
		return model.OwnerQuestion{}, false, fmt.Errorf("read the recorded answers of task %q: %w; nothing was asked, ask again", q.TaskID, err)
	}
	for i := len(qs) - 1; i >= 0; i-- {
		old := qs[i]
		if old.Binding() && len(q.WidenPaths) > 0 && !slices.ContainsFunc(q.WidenPaths, func(p string) bool {
			return !slices.Contains(old.WidenPaths, p)
		}) {
			return old, true, nil
		}
	}
	return model.OwnerQuestion{}, false, nil
}

// recordedScopeAnswer is the ID of the answered question that settles scope question q, if any (SCENARIOS SC-28).
func (s *Service) recordedScopeAnswer(ctx context.Context, q model.OwnerQuestion) (string, bool, error) {
	bound, ok, err := s.boundScopeAnswer(ctx, q)
	if err != nil || !ok {
		return "", false, err
	}
	s.log.InfoContext(ctx, "owner: scope question answered from the task's recorded answer", "task_id", q.TaskID,
		"run_id", q.RunID, "project", q.Project, "question_id", bound.ID)
	return bound.ID, true, nil
}

// AskRun asks a run's tool question once and supersedes the run's other open tool questions (see SCENARIOS AW-24).
func (s *Service) AskRun(ctx context.Context, q model.OwnerQuestion) (string, error) {
	if err := scopeQuestionPaths(q); err != nil {
		return "", fmt.Errorf("owner: ask the %s question of run %q: %w", q.Kind, q.RunID, err)
	}
	id, ok, err := s.recordedScopeAnswer(ctx, q)
	if !ok && err == nil {
		id, err = s.askOnce(ctx, q, SupersededQuestionAnswer)
	}
	if err != nil {
		return "", fmt.Errorf("owner: ask the %s question of run %q: %w", q.Kind, q.RunID, err)
	}
	return id, nil
}
