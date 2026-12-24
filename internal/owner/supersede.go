package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// SupersededDetail joins the old and the new task in the task_superseded detail; the reason follows after ": "
// (see SCENARIOS OA-48).
const SupersededDetail = " superseded by "

// MovedDetail is the task_edited detail of a task whose wait moved: the old task, its replacement, the old task again.
const MovedDetail = "fanin moved the wait from %s to %s: %s was replaced"

// The rank notes that close the task_superseded detail (SCENARIOS OA-67).
const (
	// RankInheritedDetail is followed by the rank the replacement took over.
	RankInheritedDetail = "; inherited rank "
	// RankKeptDetail notes that the replaced task had no rank, so the replacement keeps its own place.
	RankKeptDetail = "; replaced task has no rank, replacement keeps its own place"
)

// The expedite a replacement takes over (SCENARIOS OA-103).
const (
	// ExpediteFromDetail ends the copied task_expedited detail; the replaced task follows.
	ExpediteFromDetail = " from "
	// ExpediteInheritedDetail joins the replacement and the replaced task in the task_superseded detail.
	ExpediteInheritedDetail = " inherited the expedite of "
)

// Supersede points the failed or canceled task old at by, which takes over every wait on old: the stuck questions
// of the tasks that no longer are stranded close and task_superseded is appended with the actor of ctx. A bad pair
// is ErrBadReplacement naming the rule and changes nothing (see SCENARIOS OA-48).
func (s *Service) Supersede(ctx context.Context, old, by model.TaskID, reason string) error {
	old = model.TaskID(strings.TrimSpace(string(old)))
	by = model.TaskID(strings.TrimSpace(string(by)))
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return SupersedeTx(ctx, tx, old, by, reason)
	}); err != nil {
		return fmt.Errorf("owner: supersede task %q by %q: %w", old, by, err)
	}
	return nil
}

// SupersedeTx is Supersede inside tx; cancel and task creation share its rules (see SCENARIOS OA-49).
func SupersedeTx(ctx context.Context, tx *store.Tx, old, by model.TaskID, reason string) error {
	task, deps, err := checkSupersede(ctx, tx, old, by)
	if err != nil {
		return err
	}
	if err := tx.SetTaskSupersededBy(ctx, old, by); err != nil {
		return err
	}
	if err := inheritFixTx(ctx, tx, old, by); err != nil {
		return err
	}
	expedite, err := inheritExpediteTx(ctx, tx, old, by)
	if err != nil {
		return err
	}
	rank, err := inheritRankTx(ctx, tx, old, by)
	if err != nil {
		return err
	}
	detail := withReason(string(old)+SupersededDetail+string(by), reason) + expedite + rank
	if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskSuperseded, Project: task.Project, TaskID: old,
		Detail: detail}); err != nil {
		return err
	}
	projects := []string{task.Project}
	for _, d := range deps {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskEdited, Project: d.Project, TaskID: d.ID,
			Actor: model.ActorFanind, Detail: fmt.Sprintf(MovedDetail, old, by, old)}); err != nil {
			return err
		}
		if !slices.Contains(projects, d.Project) {
			projects = append(projects, d.Project)
		}
	}
	return closeUnstranded(ctx, tx, projects)
}

// inheritFixTx hands the fix lane, the fix-for links and the priority of old to by while by is still open (OA-63).
func inheritFixTx(ctx context.Context, tx *store.Tx, old, by model.TaskID) error {
	repl, err := tx.Task(ctx, by)
	if err != nil {
		return err
	}
	if repl.State.Terminal() || repl.State == model.TaskPostMerge {
		return nil
	}
	return tx.InheritFix(ctx, old, by)
}

// inheritExpediteTx copies the task_expedited of old to by while by is open and in the fix lane, without start_now
// (OA-103). It returns the detail note.
func inheritExpediteTx(ctx context.Context, tx *store.Tx, old, by model.TaskID) (string, error) {
	repl, err := tx.Task(ctx, by)
	if err != nil {
		return "", err
	}
	if repl.State.Terminal() || repl.State == model.TaskPostMerge || !repl.FixLane {
		return "", nil
	}
	ev, err := tx.LastTaskEvent(ctx, old, model.EventTaskExpedited)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	detail := ev.Detail
	if ev.Attrs[model.AttrStartNow] == model.AttrTrue {
		detail = strings.TrimSuffix(detail, model.ExpediteNowSuffix)
	}
	if from := ev.Attrs[model.AttrInheritedFrom]; from != "" {
		detail = strings.TrimSuffix(detail, ExpediteFromDetail+from)
	}
	if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskExpedited, Project: repl.Project, TaskID: by,
		Detail: detail + ExpediteFromDetail + string(old),
		Attrs:  model.Attrs{model.AttrInheritedFrom: string(old)}}); err != nil {
		return "", err
	}
	return "; " + string(by) + ExpediteInheritedDetail + string(old), nil
}

// inheritRankTx gives an open by the rank of old so the tasks ranked behind old stay behind by (OA-67). It returns
// the detail note; an old without a rank leaves by in place.
func inheritRankTx(ctx context.Context, tx *store.Tx, old, by model.TaskID) (string, error) {
	repl, err := tx.Task(ctx, by)
	if err != nil {
		return "", err
	}
	if repl.State != model.TaskQueued && repl.State != model.TaskPaused {
		return "", nil
	}
	prev, err := tx.Task(ctx, old)
	if err != nil {
		return "", err
	}
	if prev.Rank <= 0 {
		return RankKeptDetail, nil
	}
	if err := tx.SetTaskRank(ctx, by, prev.Rank); err != nil {
		return "", err
	}
	return RankInheritedDetail + strconv.FormatInt(prev.Rank, 10), nil
}

// checkSupersede returns old, and the queued tasks that wait on it, once old may be superseded by by: old is failed
// or canceled, by is another task of its project that is not canceled, and neither the chain nor the waits from by
// come back to it.
func checkSupersede(ctx context.Context, tx *store.Tx, old, by model.TaskID) (model.Task, []model.Task, error) {
	if old == by {
		return model.Task{}, nil, fmt.Errorf("%w: task %q cannot supersede itself; name the task that replaces it",
			ErrBadReplacement, old)
	}
	task, err := knownTask(ctx, tx, old)
	if err != nil {
		return model.Task{}, nil, err
	}
	if task.State != model.TaskFailed && task.State != model.TaskCanceled {
		return model.Task{}, nil, fmt.Errorf("%w: task %q is %s; only a %s or %s task can be superseded",
			ErrBadReplacement, old, task.State, model.TaskFailed, model.TaskCanceled)
	}
	repl, err := knownTask(ctx, tx, by)
	if err != nil {
		return model.Task{}, nil, err
	}
	switch {
	case repl.Project != task.Project:
		return model.Task{}, nil, fmt.Errorf("%w: replacement %q belongs to project %s, not %s", ErrBadReplacement, by,
			repl.Project, task.Project)
	case repl.State == model.TaskCanceled:
		return model.Task{}, nil, fmt.Errorf("%w: replacement %q is %s; name a task that can still get done",
			ErrBadReplacement, by, repl.State)
	}
	lookup := func(id model.TaskID) (model.Task, error) {
		t, err := tx.Task(ctx, id)
		if id == old {
			t.SupersededBy = by
		}
		return t, err
	}
	switch _, err := model.ResolveAfter(old, lookup); {
	case errors.Is(err, model.ErrSupersedeCycle), errors.Is(err, model.ErrSupersedeTooLong):
		return model.Task{}, nil, fmt.Errorf("%w: superseding %q by %q: %w", ErrBadReplacement, old, by, err)
	case err != nil:
		return model.Task{}, nil, err
	}
	if err := checkCircle(ctx, tx, old, by); err != nil {
		return model.Task{}, nil, err
	}
	deps, err := dependents(ctx, tx, task)
	if err != nil {
		return model.Task{}, nil, err
	}
	return task, deps, nil
}

// knownTask reads task id; a missing one is ErrBadReplacement.
func knownTask(ctx context.Context, tx *store.Tx, id model.TaskID) (model.Task, error) {
	t, err := tx.Task(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return model.Task{}, fmt.Errorf("%w: %q is no task; list the tasks with 'fanin task list'", ErrBadReplacement, id)
	}
	return t, err
}

// closeUnstranded closes the open stuck questions of the queued tasks of projects that no longer are stranded.
func closeUnstranded(ctx context.Context, tx *store.Tx, projects []string) error {
	var all []model.Task
	for _, p := range projects {
		tasks, err := tx.ProjectTasks(ctx, p)
		if err != nil {
			return err
		}
		all = append(all, tasks...)
	}
	for _, t := range all {
		if t.State != model.TaskQueued {
			continue
		}
		q, err := tx.OpenTaskQuestion(ctx, t.ID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && q.Kind != model.QuestionStuck) {
			continue
		}
		if err != nil {
			return err
		}
		if _, stuck, err := stuckQuestion(ctx, tx, t); err != nil || stuck {
			if err != nil {
				return err
			}
			continue
		}
		if err := tx.CloseTaskQuestions(ctx, t.ID, model.QuestionStuck,
			fmt.Sprintf("%s%s is %s", StaleAnswer, t.ID, t.State)); err != nil {
			return err
		}
	}
	return nil
}
