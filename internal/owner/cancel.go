package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// DefaultCancelReason is the reason of a cancel that gives none.
const DefaultCancelReason = "cancelled by the owner"

// cancelAnswer closes the open question of a cancelled task.
const cancelAnswer = "task cancelled: "

// ReplacedDetail follows the reason in the task_cancelled detail of a cancel with a replacement; the replacement
// and, after " for ", the tasks whose waits moved to it follow (see SCENARIOS OA-22).
const ReplacedDetail = "; replaced by "

// replacedFor introduces the tasks whose waits moved to the replacement.
const replacedFor = " for "

// Cancel ends a task for good with reason: its open run and question close, the task becomes canceled and
// task_cancelled is appended last. A done, merged or canceled task is ErrNotCancellable (see SCENARIOS OA-8).
// A non-empty replacement takes over the waits of the queued tasks that waited on it; without one each of them
// drops its wait on the task and is asked nothing (see SCENARIOS OA-22); a title never names a
// replacement (OA-47). The replacement also becomes the superseded_by of the task (OA-49).
func (s *Service) Cancel(ctx context.Context, id, replacement model.TaskID, reason string) error {
	return s.CancelWith(ctx, id, replacement, reason, false)
}

// CancelCascade is Cancel that also cancels, recursively and with the same reason, the queued tasks that wait on
// the task (see SCENARIOS OA-22).
func (s *Service) CancelCascade(ctx context.Context, id model.TaskID, reason string) error {
	return s.CancelWith(ctx, id, "", reason, true)
}

// CancelWith is Cancel with the cascade flag; a cascade and a replacement exclude each other.
func (s *Service) CancelWith(ctx context.Context, id, replacement model.TaskID, reason string, cascade bool) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = DefaultCancelReason
	}
	replacement = model.TaskID(strings.TrimSpace(string(replacement)))
	var asked []askedQuestion
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		asked, err = cancelWithTx(ctx, tx, id, replacement, reason, cascade)
		return err
	})
	if err != nil {
		return fmt.Errorf("owner: cancel task %q: %w", id, err)
	}
	s.notifyAll(ctx, asked)
	s.ended(ctx, id)
	return nil
}

// SetEnded sets the call that follows a cancel with the project of the cancelled task, to close its PR (SCENARIOS
// PC-1); call it before serving. Without one a cancel closes nothing and the periodic sweep does (PC-4).
func (s *Service) SetEnded(f func(ctx context.Context, project string)) { s.onEnded = f }

// ended calls the ended hook for the project of task id; an unreadable task is left to the periodic sweep.
func (s *Service) ended(ctx context.Context, id model.TaskID) {
	if s.onEnded == nil {
		return
	}
	t, err := s.store.Task(ctx, id)
	if err != nil {
		s.log.WarnContext(ctx, "owner: task read after cancel failed; the periodic sweep closes its PR", "task_id", id,
			"err", err)
		return
	}
	s.onEnded(ctx, t.Project)
}

// cancelWithTx is CancelWith inside tx; reason is already trimmed and not empty.
func cancelWithTx(ctx context.Context, tx *store.Tx, id, replacement model.TaskID, reason string, cascade bool) (
	[]askedQuestion, error) {
	asked, err := cancelTx(ctx, tx, id, replacement, reason, cascade)
	if err != nil || replacement == "" {
		return asked, err
	}
	return asked, interveneTask(ctx, tx, id, model.InterventionTaskCancelReplace)
}

// CancelReplacedTx is Cancel of id with replacement inside tx, for a cancel fanind takes on its own (SCENARIOS SC-14).
func CancelReplacedTx(ctx context.Context, tx *store.Tx, id, replacement model.TaskID, reason string) error {
	_, err := cancelTx(ctx, tx, id, replacement, reason, false)
	return err
}

// checkCancel refuses a cancel the owner service would refuse: a task that ended, a replacement together with a
// cascade, or a bad replacement. It returns the task and the tasks that wait on it.
func checkCancel(ctx context.Context, tx *store.Tx, id, replacement model.TaskID, cascade bool) (model.Task, []model.Task, error) {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return model.Task{}, nil, err
	}
	if task.State.Terminal() || task.State == model.TaskPostMerge {
		return model.Task{}, nil, fmt.Errorf("%w: task %q is %s; only an open task that is not merged can be cancelled",
			ErrNotCancellable, id, task.State)
	}
	if cascade && replacement != "" {
		return model.Task{}, nil, fmt.Errorf("%w: cancel of %q names replacement %q and a cascade; use one: the replacement keeps the "+
			"dependents, the cascade cancels them", ErrBadReplacement, id, replacement)
	}
	deps, err := dependents(ctx, tx, task)
	if err != nil {
		return model.Task{}, nil, err
	}
	if replacement != "" {
		if err := checkReplacement(ctx, tx, task, replacement, deps); err != nil {
			return model.Task{}, nil, err
		}
	}
	return task, deps, nil
}

// cancelTx is Cancel inside tx; it returns the questions it asked the dependents.
func cancelTx(ctx context.Context, tx *store.Tx, id, replacement model.TaskID, reason string, cascade bool) (
	[]askedQuestion, error) {
	task, deps, err := checkCancel(ctx, tx, id, replacement, cascade)
	if err != nil {
		return nil, err
	}
	if err := cancelRun(ctx, tx, id, reason); err != nil {
		return nil, err
	}
	if err := closeQuestions(ctx, tx, id, cancelAnswer+reason); err != nil {
		return nil, err
	}
	if err := tx.SetTaskState(ctx, id, model.TaskCanceled, reason); err != nil {
		return nil, err
	}
	detail := reason
	var asked []askedQuestion
	if replacement != "" {
		if detail, err = rewire(ctx, tx, deps, id, replacement, reason); err == nil {
			err = SupersedeTx(ctx, tx, id, replacement, "")
		}
	} else if !cascade {
		asked, err = askDependents(ctx, tx, deps)
	}
	if err != nil {
		return nil, err
	}
	if _, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskCancelled, Project: task.Project, TaskID: id,
		Detail: detail}); err != nil || !cascade {
		return asked, err
	}
	return asked, cascadeTx(ctx, tx, deps, reason)
}

// cascadeTx cancels deps, and what waits on them, with reason; one that ended meanwhile is left alone.
func cascadeTx(ctx context.Context, tx *store.Tx, deps []model.Task, reason string) error {
	for _, d := range deps {
		cur, err := tx.Task(ctx, d.ID)
		if err != nil {
			return err
		}
		if cur.State.Terminal() {
			continue
		}
		if _, err := cancelTx(ctx, tx, d.ID, "", reason, true); err != nil {
			return err
		}
	}
	return nil
}

// checkReplacement refuses a replacement for task that is task itself, unknown, of another project, failed or
// canceled, or that would wait on itself once deps wait on it.
func checkReplacement(ctx context.Context, tx *store.Tx, task model.Task, repl model.TaskID, deps []model.Task) error {
	if repl == task.ID {
		return fmt.Errorf("%w: task %q cannot replace itself; name another task of project %s", ErrBadReplacement,
			repl, task.Project)
	}
	r, err := tx.Task(ctx, repl)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("%w: replacement %q is no task; list the tasks with 'fanin task list'", ErrBadReplacement,
			repl)
	case err != nil:
		return err
	case r.Project != task.Project:
		return fmt.Errorf("%w: replacement %q belongs to project %s, not %s", ErrBadReplacement, repl, r.Project,
			task.Project)
	case r.State == model.TaskFailed || r.State == model.TaskCanceled:
		return fmt.Errorf("%w: replacement %q is %s; name a task that can still get done", ErrBadReplacement, repl,
			r.State)
	}
	all, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return err
	}
	if path := cyclePath(all, task.ID, repl, deps); path != nil {
		return fmt.Errorf("%w: replacement %q would wait on itself: %s; name a task that does not wait on %s",
			ErrBadReplacement, repl, joinIDs(path, " -> "), task.ID)
	}
	return nil
}

// cyclePath returns the waits from repl back to repl once each of deps waits on repl instead of id, or nil.
func cyclePath(all []model.Task, id, repl model.TaskID, deps []model.Task) []model.TaskID {
	after := make(map[model.TaskID][]model.TaskID, len(all))
	for _, t := range all {
		after[t.ID] = t.After
	}
	isDep := make(map[model.TaskID]bool, len(deps))
	for _, d := range deps {
		isDep[d.ID] = true
		after[d.ID] = rewired(d.After, id, repl)
	}
	seen := map[model.TaskID]bool{}
	var walk func(n model.TaskID, path []model.TaskID) []model.TaskID
	walk = func(n model.TaskID, path []model.TaskID) []model.TaskID {
		path = append(slices.Clone(path), n)
		if isDep[n] {
			return append(path, repl)
		}
		if seen[n] {
			return nil
		}
		seen[n] = true
		for _, a := range after[n] {
			if p := walk(a, path); p != nil {
				return p
			}
		}
		return nil
	}
	return walk(repl, nil)
}

// rewired returns after with id replaced by repl, each task once.
func rewired(after []model.TaskID, id, repl model.TaskID) []model.TaskID {
	out := make([]model.TaskID, 0, len(after))
	for _, a := range after {
		if a == id {
			a = repl
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// rewiredVerified is the verified waits of d after id became repl: a verified wait on id makes the one on repl verified.
func rewiredVerified(d model.Task, id, repl model.TaskID) []model.TaskID {
	out := make([]model.TaskID, 0, len(d.AfterVerified))
	for _, a := range d.AfterVerified {
		if a == id {
			a = repl
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// rewire moves the waits of deps from id to repl and returns the task_cancelled detail that records it.
func rewire(ctx context.Context, tx *store.Tx, deps []model.Task, id, repl model.TaskID, reason string) (string,
	error) {
	ids := make([]model.TaskID, 0, len(deps))
	for _, d := range deps {
		if err := tx.SetTaskAfterLevels(ctx, d.ID, rewired(d.After, id, repl), rewiredVerified(d, id, repl)); err != nil {
			return "", err
		}
		ids = append(ids, d.ID)
	}
	detail := reason + ReplacedDetail + string(repl)
	if len(ids) > 0 {
		detail += replacedFor + joinIDs(ids, ", ")
	}
	return detail, nil
}

// askDependents asks the stuck question of each dependent that has no open question.
func askDependents(ctx context.Context, tx *store.Tx, deps []model.Task) ([]askedQuestion, error) {
	var out []askedQuestion
	for _, d := range deps {
		a, ok, err := askStuckTx(ctx, tx, d)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// joinIDs joins ids with sep.
func joinIDs(ids []model.TaskID, sep string) string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return strings.Join(out, sep)
}

// askedQuestion is a question stored in a transaction; its note goes out once the transaction commits.
type askedQuestion struct {
	project, id string
	q           model.OwnerQuestion
}

// askStuckTx stores the stuck question of task unless it has an open question or is not stuck.
func askStuckTx(ctx context.Context, tx *store.Tx, task model.Task) (askedQuestion, bool, error) {
	task, err := releaseSettledTx(ctx, tx, task)
	if err != nil {
		return askedQuestion{}, false, err
	}
	if _, err := tx.OpenTaskQuestion(ctx, task.ID); !errors.Is(err, store.ErrNotFound) {
		return askedQuestion{}, false, err
	}
	q, ok, err := stuckQuestion(ctx, tx, task)
	if err != nil || !ok {
		return askedQuestion{}, false, err
	}
	id, err := tx.AskQuestion(ctx, q)
	if err != nil {
		return askedQuestion{}, false, err
	}
	return askedQuestion{project: task.Project, id: id, q: q}, true, nil
}

// releaseSettledTx drops the waits of a queued task that no question can settle: those ending in a canceled task
// (SCENARIOS OA-22) and a follow-up's last open wait on its failed source (OC-72). It returns the task as it is then.
func releaseSettledTx(ctx context.Context, tx *store.Tx, task model.Task) (model.Task, error) {
	task, err := releaseCanceledTx(ctx, tx, task)
	if err != nil {
		return task, err
	}
	return releaseFailedSourceTx(ctx, tx, task)
}

// releaseCanceledTx drops the waits of a queued task that end in a canceled task, as the answer release would,
// closes its stuck question, records the decision and appends task_released. It returns the task as it is then
// (see SCENARIOS OA-22).
func releaseCanceledTx(ctx context.Context, tx *store.Tx, task model.Task) (model.Task, error) {
	if task.State != model.TaskQueued {
		return task, nil
	}
	dead, err := strandedOn(ctx, tx, task)
	if err != nil {
		return task, err
	}
	dead = slices.DeleteFunc(dead, func(d stranded) bool { return d.end.State != model.TaskCanceled })
	if len(dead) == 0 {
		return task, nil
	}
	ids := make([]string, 0, len(dead))
	ends := make([]string, 0, len(dead))
	keep := slices.Clone(task.After)
	for _, d := range dead {
		keep = slices.DeleteFunc(keep, func(a model.TaskID) bool { return a == d.wait })
		ids = append(ids, string(d.wait))
		ends = append(ends, string(d.end.ID))
	}
	detail := withReason(ReleaseDetail+strings.Join(ids, ", "), ReleaseDecisionWhy)
	opts, chosen := stuckFacts{dead: ends}.options(StuckRelease, StuckRelease, StuckCancel)
	if _, err := tx.AddDecision(ctx, model.Decision{TaskID: task.ID,
		Question: fmt.Sprintf("%s waits on canceled %s, which has no replacement: drop the wait?", task.ID,
			strings.Join(ends, ", ")),
		Options: opts, Chosen: chosen, Why: ReleaseDecisionWhy}); err != nil {
		return task, err
	}
	return dropWaitsTx(ctx, tx, task, keep, detail)
}

// releaseFailedSourceTx releases a queued follow-up whose only open wait is on its failed source (OC-72).
func releaseFailedSourceTx(ctx context.Context, tx *store.Tx, task model.Task) (model.Task, error) {
	if task.State != model.TaskQueued {
		return task, nil
	}
	wait, end, ok, err := sourceWait(ctx, tx, task)
	if err != nil || !ok || end.State != model.TaskFailed {
		return task, err
	}
	keep := slices.DeleteFunc(slices.Clone(task.After), func(a model.TaskID) bool { return a == wait })
	return dropWaitsTx(ctx, tx, task, keep, withReason(ReleaseDetail+string(wait), ReleaseSourceWhy))
}

// dropWaitsTx sets task's waits to keep, closes its stuck question and appends task_released with detail.
func dropWaitsTx(ctx context.Context, tx *store.Tx, task model.Task, keep []model.TaskID, detail string) (
	model.Task, error) {
	if err := tx.SetTaskAfter(ctx, task.ID, keep); err != nil {
		return task, err
	}
	if err := tx.CloseTaskQuestions(ctx, task.ID, model.QuestionStuck, detail); err != nil {
		return task, err
	}
	if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskReleased, Project: task.Project,
		TaskID: task.ID, Detail: detail}); err != nil {
		return task, err
	}
	task.After = keep
	return task, nil
}

// notifyAll pushes a note about each asked question.
func (s *Service) notifyAll(ctx context.Context, asked []askedQuestion) {
	for _, a := range asked {
		s.notifyQuestion(ctx, a.project, a.id, a.q)
	}
}
