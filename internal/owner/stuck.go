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

// Texts of resume and release events (see SCENARIOS OA-11, OA-12).
const (
	// ResumeDetail starts the task_resumed detail; the owner's reason follows after ": ".
	ResumeDetail = "resumed by the owner"
	// ReleaseDetail starts the task_released detail; the dropped task IDs and the reason follow.
	ReleaseDetail = "released by the owner: dropped "
	// RetryGateDetail starts the gate_retried detail; the reason follows after ": " (OA-17).
	RetryGateDetail = "gate retried by the owner"
	// MarkDoneDetail starts the task_marked_done detail and ends the open run; the reason follows (OA-17).
	MarkDoneDetail = "marked done by the owner"
	// StaleAnswer starts the answer of a stuck question whose task is no longer stuck (OA-18).
	StaleAnswer = "no longer stuck: "
)

// The options of a stuck question; the answer runs the command of the same name (see SCENARIOS OA-13..OA-15).
const (
	StuckResume            = "resume"
	StuckRelease           = "release"
	StuckReleaseDependents = "release dependents"
	StuckCancel            = "cancel"
	StuckRetryGate         = "retry gate"
	StuckMarkDone          = "mark done"
	// StuckKeepCIHold keeps the ci hold of a canceled fix task; StuckLiftCIHold lifts it (MG-8).
	StuckKeepCIHold = "keep ci hold"
	StuckLiftCIHold = "lift ci hold"
	// StuckRequeueCIFix queues the fix task of a ci hold again with the owner's hint (MG-17).
	StuckRequeueCIFix = "requeue fix"
	// StuckRedirect resumes a runaway task with the owner's text for its next run (AW-40).
	StuckRedirect = "redirect"
	// StuckAnswerReason is the reason the command of an answered stuck question records, with the question ID.
	StuckAnswerReason = "owner answered question "
)

// ResumeTask queues a paused, needs_owner or failed task, or a running one whose run never started, for a fresh run: its open run ends canceled, its
// questions close and task_resumed is appended (see SCENARIOS OA-11).
func (s *Service) ResumeTask(ctx context.Context, id model.TaskID, reason string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return resumeTx(ctx, tx, id, reason)
	}); err != nil {
		return fmt.Errorf("owner: resume task %q: %w", id, err)
	}
	return nil
}

// ReleaseTask drops the waits of a queued task on failed or canceled tasks and appends task_released; a
// non-empty drop names the one wait to drop, which must be on a failed or canceled task (see SCENARIOS OA-12).
func (s *Service) ReleaseTask(ctx context.Context, id, drop model.TaskID, reason string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return releaseTx(ctx, tx, id, drop, reason)
	}); err != nil {
		return fmt.Errorf("owner: release task %q: %w", id, err)
	}
	return nil
}

// AskStuck asks the owner about a task that stopped without a result the scheduler acts on, unless it has an
// open question; asked is false when there was nothing to ask (see SCENARIOS OA-13, OA-14, OA-16).
func (s *Service) AskStuck(ctx context.Context, id model.TaskID) (asked bool, err error) {
	return s.AskStuckWith(ctx, id, nil)
}

// AskStuckWith is AskStuck that first runs before, if set, in the same transaction (see SCENARIOS OA-16).
func (s *Service) AskStuckWith(ctx context.Context, id model.TaskID, before func(context.Context, *store.Tx) error) (
	asked bool, err error) {
	var a askedQuestion
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		asked = false
		if before != nil {
			if err := before(ctx, tx); err != nil {
				return err
			}
		}
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		a, asked, err = askStuckTx(ctx, tx, task)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("owner: ask about stuck task %q: %w", id, err)
	}
	if asked {
		s.notifyAll(ctx, []askedQuestion{a})
	}
	return asked, nil
}

// answerStuck closes the stuck question q and runs the command its answer d names, in one transaction.
// An answer to a question whose task no longer is stuck closes it with a note and runs no command (OA-18). An
// auto answer is fanin's own: it records fanin as the answerer and logs auto_answered (OA-23).
func (s *Service) answerStuck(ctx context.Context, q model.OwnerQuestion, d Delivery, auto bool) (note string, err error) {
	reason, by := StuckAnswerReason+q.ID, model.AnsweredByOwner
	if auto {
		reason, by = AutoAnswerReason+q.ID, model.AnsweredByFanin
	}
	var asked []askedQuestion
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		note, asked = "", nil
		task, err := tx.Task(ctx, q.TaskID)
		if err != nil {
			return err
		}
		if _, stuck, err := stuckQuestion(ctx, tx, task); err != nil || !stuck {
			if err == nil {
				note = fmt.Sprintf("%s%s is %s", StaleAnswer, task.ID, task.State)
				err = tx.AnswerQuestion(ctx, q.ID, note, model.AnsweredByFanin)
			}
			if err == nil && auto {
				err = fmt.Errorf("%w: question %q of task %q is stale: %s", ErrAutoRefused, q.ID, q.TaskID, note)
			}
			return err
		}
		if err := tx.AnswerQuestion(ctx, q.ID, d.Text, by); err != nil {
			return err
		}
		if asked, err = runStuckCommand(ctx, tx, q, d, reason); err != nil {
			return err
		}
		if !auto {
			return nil
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventAutoAnswered, Project: task.Project, TaskID: q.TaskID,
			Detail: fmt.Sprintf(AutoAnswerDetail, q.TaskID, d.Text)})
		return err
	})
	if err != nil {
		return "", fmt.Errorf("owner: answer stuck question %q of task %q: %w", q.ID, q.TaskID, err)
	}
	s.notifyAll(ctx, asked)
	return note, nil
}

func resumeTx(ctx context.Context, tx *store.Tx, id model.TaskID, reason string) error {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if !slices.Contains([]model.TaskState{model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed}, task.State) &&
		!neverStarted(ctx, tx, task) {
		return fmt.Errorf("%w: task %q is %s; resume takes a %s, %s or %s task, or a running one whose run never started",
			ErrNotResumable, id, task.State, model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed)
	}
	detail := withReason(ResumeDetail, reason)
	var runID model.RunID
	run, err := tx.LatestRun(ctx, id)
	switch {
	case err == nil:
		if !run.State.Terminal() {
			runID = run.ID
		}
	case !errors.Is(err, store.ErrNotFound):
		return err
	}
	if err := cancelRun(ctx, tx, id, detail); err != nil {
		return err
	}
	if err := closeQuestions(ctx, tx, id, detail); err != nil {
		return err
	}
	if err := tx.SetTaskState(ctx, id, model.TaskQueued, detail); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: task.Project, TaskID: id,
		RunID: runID, Detail: detail})
	return err
}

// neverStarted reports whether task is running on a run that is starting and has no pane, so no worker exists.
func neverStarted(ctx context.Context, tx *store.Tx, task model.Task) bool {
	if task.State != model.TaskRunning {
		return false
	}
	run, err := tx.LatestRun(ctx, task.ID)
	return err == nil && run.State == model.RunStarting && run.Worker.Pane == ""
}

// releaseTx is ReleaseTask inside tx.
func releaseTx(ctx context.Context, tx *store.Tx, id, drop model.TaskID, reason string) error {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if task.State != model.TaskQueued {
		return fmt.Errorf("%w: task %q is %s; release takes a %s task that waits on a %s or %s one",
			ErrNotStranded, id, task.State, model.TaskQueued, model.TaskFailed, model.TaskCanceled)
	}
	dead, err := strandedOn(ctx, tx, task)
	if err != nil {
		return err
	}
	if drop != "" {
		i := slices.IndexFunc(dead, func(d model.Task) bool { return d.ID == drop })
		if i < 0 {
			return fmt.Errorf("%w: task %q does not wait on a %s or %s task %q; --drop-after takes one of %s",
				ErrNotStranded, id, model.TaskFailed, model.TaskCanceled, drop, deadIDs(dead))
		}
		dead = dead[i : i+1]
	}
	if len(dead) == 0 {
		return fmt.Errorf("%w: task %q waits on no %s or %s task; it starts once its waits are done",
			ErrNotStranded, id, model.TaskFailed, model.TaskCanceled)
	}
	ids := make([]string, 0, len(dead))
	keep := slices.DeleteFunc(slices.Clone(task.After), func(a model.TaskID) bool {
		return slices.ContainsFunc(dead, func(d model.Task) bool { return d.ID == a })
	})
	for _, d := range dead {
		ids = append(ids, string(d.ID))
	}
	detail := withReason(ReleaseDetail+strings.Join(ids, ", "), reason)
	if err := tx.SetTaskAfter(ctx, id, keep); err != nil {
		return err
	}
	if err := closeQuestions(ctx, tx, id, detail); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskReleased, Project: task.Project, TaskID: id,
		Detail: detail})
	return err
}

// deadIDs lists the IDs of dead tasks for an error message, or "none".
func deadIDs(dead []model.Task) string {
	if len(dead) == 0 {
		return "none"
	}
	ids := make([]string, 0, len(dead))
	for _, d := range dead {
		ids = append(ids, string(d.ID))
	}
	return strings.Join(ids, ", ")
}

// stuckQuestion builds the stuck question of task; ok is false when the task is not stuck.
func stuckQuestion(ctx context.Context, tx *store.Tx, task model.Task) (q model.OwnerQuestion, ok bool, err error) {
	q = model.OwnerQuestion{TaskID: task.ID, Kind: model.QuestionStuck}
	switch task.State {
	case model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed:
		q.Question = fmt.Sprintf("%s is %s", task.ID, task.State)
		ev, err := tx.LastTaskEvent(ctx, task.ID, model.EventTaskState)
		switch {
		case err == nil && ev.Detail != "":
			q.Question += ": " + ev.Detail
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return q, false, err
		}
		labels := []string{StuckResume}
		if task.State == model.TaskNeedsOwner {
			run, err := tx.LatestRun(ctx, task.ID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return q, false, err
			}
			if h, ok, err := ciHoldOf(ctx, tx, task.ID); err != nil {
				return q, false, err
			} else if ok && reportedNothing(run) {
				q.Question = fmt.Sprintf("%s found no code defect for %s hold %s: %s", task.ID, h.Kind, h.ID, h.Reason)
				q.Options = ciNothingOptions()
				return q, true, nil
			}
			if reportedPR(run) {
				labels = []string{StuckRetryGate, StuckResume}
			}
			labels = append(labels, StuckMarkDone)
		}
		if task.State == model.TaskFailed {
			deps, err := dependents(ctx, tx, task)
			if err != nil {
				return q, false, err
			}
			if len(deps) > 0 {
				labels = append(labels, StuckReleaseDependents)
			}
		}
		q.Options = options(append(labels, StuckCancel)...)
		return q, true, nil
	case model.TaskQueued:
		dead, err := strandedOn(ctx, tx, task)
		if err != nil || len(dead) == 0 {
			return q, false, err
		}
		waits := make([]string, 0, len(dead))
		for _, d := range dead {
			waits = append(waits, fmt.Sprintf("%s %s", d.State, d.ID))
		}
		q.Question = fmt.Sprintf("%s waits on %s", task.ID, strings.Join(waits, ", "))
		q.Options = options(StuckRelease, StuckCancel)
		return q, true, nil
	case model.TaskCanceled:
		h, ok, err := ciHoldOf(ctx, tx, task.ID)
		if err != nil || !ok {
			return q, false, err
		}
		q.Question = fmt.Sprintf("%s is %s; %s hold %s still stands: %s", task.ID, task.State, h.Kind, h.ID, h.Reason)
		q.Options = options(StuckKeepCIHold, StuckLiftCIHold)
		return q, true, nil
	}
	return q, false, nil
}

// ciHoldOf returns the active ci hold whose fix task is task; ok is false when there is none.
func ciHoldOf(ctx context.Context, tx *store.Tx, task model.TaskID) (model.Hold, bool, error) {
	t, err := tx.Task(ctx, task)
	if err != nil {
		return model.Hold{}, false, err
	}
	holds, err := tx.Holds(ctx, t.Project)
	if err != nil {
		return model.Hold{}, false, err
	}
	for _, h := range holds {
		if h.Kind == model.HoldCI && h.FixTask == task {
			return h, true, nil
		}
	}
	return model.Hold{}, false, nil
}

// strandedOn returns the tasks task waits on that are failed or canceled.
func strandedOn(ctx context.Context, tx *store.Tx, task model.Task) ([]model.Task, error) {
	var out []model.Task
	for _, a := range task.After {
		t, err := tx.Task(ctx, a)
		if err != nil {
			return nil, err
		}
		if t.State == model.TaskFailed || t.State == model.TaskCanceled {
			out = append(out, t)
		}
	}
	return out, nil
}

// dependents returns the queued tasks of task's project that wait on it.
func dependents(ctx context.Context, tx *store.Tx, task model.Task) ([]model.Task, error) {
	all, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(t model.Task) bool {
		return t.State != model.TaskQueued || !slices.Contains(t.After, task.ID)
	}), nil
}

// ciNothingOptions are the options of a ci fix task that reported nothing; lifting is the recommended first one.
func ciNothingOptions() []model.Option {
	return []model.Option{
		{Label: StuckLiftCIHold, Description: "lift the hold; the next merge clears a red base no code fix can"},
		{Label: StuckRequeueCIFix, Description: "queue the fix task again with your hint as text", FreeText: true},
		{Label: StuckKeepCIHold, Description: "keep the hold as it is"},
	}
}

func options(labels ...string) []model.Option {
	out := make([]model.Option, 0, len(labels))
	for _, l := range labels {
		out = append(out, model.Option{Label: l})
	}
	return out
}

// withReason appends the trimmed reason to base after ": ", or returns base when there is none.
func withReason(base, reason string) string {
	if reason = strings.TrimSpace(reason); reason != "" {
		return base + ": " + reason
	}
	return base
}

// The options of a mockup question (see SCENARIOS MG-13).
const (
	MockupApprove = "approve"
	MockupChanges = "request changes"
	MockupReject  = "reject"
)

// RunawayOptions are the options of the question a task parked on a repeated lead asks; the redirect takes text.
func RunawayOptions() []model.Option {
	return []model.Option{
		{Label: StuckCancel, Description: "cancel the task"},
		{Label: StuckRedirect, Description: "resume the task with your text as the way out of the repeated lead", FreeText: true},
	}
}
