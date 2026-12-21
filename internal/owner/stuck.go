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
	// ReleaseDecisionWhy is the why of the decision record of a wait dropped on a task canceled without replacement.
	ReleaseDecisionWhy = "predecessor canceled without replacement"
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
	// StuckAdoptPrefix leads the label "adopt branch <b>": the task takes over the branch and PR its run reported (GH-64).
	StuckAdoptPrefix = "adopt branch "
	// StuckClosePR keeps the task's branch and drops the reported PR; the owner closes it on the forge (GH-64).
	StuckClosePR  = "close PR, keep branch"
	StuckMarkDone = "mark done"
	// StuckKeepCIHold keeps the ci hold of a canceled fix task; StuckLiftCIHold lifts it (MG-8).
	StuckKeepCIHold = "keep ci hold"
	StuckLiftCIHold = "lift ci hold"
	// StuckRequeueCIFix queues the fix task of a ci hold again with the owner's hint (MG-17).
	StuckRequeueCIFix = "requeue fix"
	// StuckRedirect resumes a runaway task with the owner's text for its next run (AW-40).
	StuckRedirect = "redirect"
	// StuckShip resumes a task paused at its run limit for one run that only ships its branch as a PR (AW-52).
	StuckShip = "open pr"
	// ShipReason is the reason the task_resumed of a StuckShip answer records.
	ShipReason = "open a PR with the current state"
	// MergeConflictMarker leads the detail of a task whose merge the forge kept refusing as not mergeable: resume, not retry gate, helps.
	MergeConflictMarker = "merge conflict persists: "
	// MissingScopeMarker leads the detail of a task whose merge the forge refused for a missing token scope: the work is fine, the owner merges it and marks it done (MG-27).
	MissingScopeMarker = "merge refused, token scope missing: "
	// StuckAnswerReason is the reason the command of an answered stuck question records, with the question ID.
	StuckAnswerReason = "owner answered question "
)

// ResumeTask queues a paused, needs_owner or failed task, or a running one whose run never started, for a fresh run: its open run ends canceled, its
// questions close and task_resumed is appended (see SCENARIOS OA-11).
func (s *Service) ResumeTask(ctx context.Context, id model.TaskID, reason string) error {
	return s.ResumeTaskNote(ctx, id, reason, nil)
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
func (s *Service) answerStuck(ctx context.Context, q model.OwnerQuestion, d Delivery, auto bool, hand string) (note string, err error) {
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
				note, err = closeStale(ctx, tx, q, task, auto, hand)
			}
			return err
		}
		if err := tx.AnswerQuestion(ctx, q.ID, d.Text, by); err != nil {
			return err
		}
		if asked, err = runStuckCommandNote(ctx, tx, q, d, reason, hand); err != nil {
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

// closeStale closes the stale stuck question q of task with a note and runs no command; an auto answer or a note for
// the next run is refused instead, nothing recorded.
func closeStale(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, task model.Task, auto bool, hand string) (string, error) {
	if hand != "" {
		return "", fmt.Errorf("%w: task %q is %s, not stuck any more; the note was not stored", ErrNoNextRun, task.ID, task.State)
	}
	note := fmt.Sprintf("%s%s is %s", StaleAnswer, task.ID, task.State)
	if err := tx.AnswerQuestion(ctx, q.ID, note, model.AnsweredByFanin); err != nil {
		return "", err
	}
	if auto {
		return note, fmt.Errorf("%w: question %q of task %q is stale: %s", ErrAutoRefused, q.ID, q.TaskID, note)
	}
	return note, nil
}

// runStuckCommandNote is runStuckCommand followed by the owner's note for the next run, if any.
func runStuckCommandNote(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, d Delivery, reason, hand string) ([]askedQuestion, error) {
	asked, err := runStuckCommand(ctx, tx, q, d, reason)
	if err != nil {
		return nil, err
	}
	return asked, appendNote(ctx, tx, q.TaskID, hand)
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
		i := slices.IndexFunc(dead, func(d stranded) bool { return d.wait == drop || d.end.ID == drop })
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
		return slices.ContainsFunc(dead, func(d stranded) bool { return d.wait == a })
	})
	for _, d := range dead {
		ids = append(ids, string(d.wait))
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

// stuckQuestion builds the stuck question of task; ok is false when the task is not stuck.
func stuckQuestion(ctx context.Context, tx *store.Tx, task model.Task) (q model.OwnerQuestion, ok bool, err error) {
	q = model.OwnerQuestion{TaskID: task.ID, Kind: model.QuestionStuck}
	switch task.State {
	case model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed:
		if parked, err := parkedOnCIHold(ctx, tx, task); err != nil || parked {
			return q, false, err
		}
		q.Question = fmt.Sprintf("%s is %s", task.ID, task.State)
		ev, err := tx.LastTaskEvent(ctx, task.ID, model.EventTaskState)
		resume := false
		switch {
		case err == nil && ev.Detail != "":
			q.Question += ": " + ev.Detail
			q.Retryable = ev.Attrs[model.AttrRetryable] == model.AttrTrue
			resume = ev.Attrs[model.AttrResume] == model.AttrTrue
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return q, false, err
		}
		waiters, err := openWaiters(ctx, tx, task)
		if err != nil {
			return q, false, err
		}
		facts := stuckFacts{waiters: waiters}
		labels, rec := []string{StuckResume}, StuckResume
		ship, shipRec, err := shipOffer(ctx, tx, task, ev)
		if err != nil {
			return q, false, err
		}
		if ship {
			labels = []string{StuckShip, StuckResume}
		}
		if task.State == model.TaskNeedsOwner {
			run, err := tx.LatestRun(ctx, task.ID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return q, false, err
			}
			if h, ok, err := ciHoldOf(ctx, tx, task.ID); err != nil {
				return q, false, err
			} else if ok && reportedNothing(run) {
				q.Question = fmt.Sprintf("%s found no code defect for %s hold %s: %s", task.ID, h.Kind, h.ID, h.Reason)
				q.Options, q.Recommended = facts.options(StuckLiftCIHold, StuckLiftCIHold, StuckRequeueCIFix,
					StuckKeepCIHold)
				return q, true, nil
			}
			if head := ev.Attrs[model.AttrAdoptBranch]; head != "" && reportedPR(run) {
				facts.adoptPR = run.Result.PR
				adopt := StuckAdoptPrefix + head
				q.Options, q.Recommended = facts.options(adopt, adopt, StuckClosePR, StuckCancel)
				return q, true, nil
			}
			if hasPR(task, run) && !strings.Contains(q.Question, MergeConflictMarker) {
				labels, rec = []string{StuckRetryGate, StuckResume}, StuckRetryGate
			}
			labels = append(labels, StuckMarkDone)
		}
		if task.State == model.TaskFailed {
			deps, err := dependents(ctx, tx, task)
			if err != nil {
				return q, false, err
			}
			if facts.dependents = len(deps); facts.dependents > 0 {
				labels = append(labels, StuckReleaseDependents)
			}
		}
		keep := waiters > 0
		if !keep {
			if keep, err = keepsTask(ctx, tx, task); err != nil {
				return q, false, err
			}
		}
		switch {
		case ship:
			rec = shipRec // facts of the branch the stopped run left (AW-52)
		case resume && task.State == model.TaskNeedsOwner:
			rec = StuckResume // the task's own failing tests, handed to the resumed run (GH-53)
		case strings.Contains(q.Question, MissingScopeMarker):
			rec = StuckMarkDone // the PR is fine; only the token cannot merge it
		case !q.Retryable && (keep || task.FixLane || facts.dependents > 0):
			// open tasks wait on it, the owner accepted its blockers, it is a fix-lane task or has an open PR: never cancel (OA-54, OA-59, OA-60)
		case !q.Retryable:
			rec = StuckCancel // a plain retry or resume ends the same way
		}
		q.Options, q.Recommended = facts.options(rec, append(labels, StuckCancel)...)
		return q, true, nil
	case model.TaskQueued:
		dead, err := strandedOn(ctx, tx, task)
		if err != nil || len(dead) == 0 {
			return q, false, err
		}
		waiters, err := openWaiters(ctx, tx, task)
		if err != nil {
			return q, false, err
		}
		facts := stuckFacts{waiters: waiters}
		waits := make([]string, 0, len(dead))
		for _, d := range dead {
			waits = append(waits, fmt.Sprintf("%s %s", d.end.State, d.end.ID))
			facts.dead = append(facts.dead, string(d.end.ID))
		}
		q.Question = fmt.Sprintf("%s waits on %s", task.ID, strings.Join(waits, ", "))
		q.Options, q.Recommended = facts.options(StuckRelease, StuckRelease, StuckCancel)
		return q, true, nil
	case model.TaskCanceled:
		h, ok, err := ciHoldOf(ctx, tx, task.ID)
		if err != nil || !ok {
			return q, false, err
		}
		q.Question = fmt.Sprintf("%s is %s; %s hold %s still stands: %s", task.ID, task.State, h.Kind, h.ID, h.Reason)
		// requeue fix cannot resume a canceled task, so keeping the hold is the only safe choice
		q.Options, q.Recommended = stuckFacts{}.options(StuckKeepCIHold, StuckKeepCIHold, StuckLiftCIHold)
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

// acceptedBlocker reports whether the newest answered question of task is a blocker question the owner accepted.
func acceptedBlocker(ctx context.Context, tx *store.Tx, task model.TaskID) (bool, error) {
	q, err := tx.LastAnsweredQuestion(ctx, task)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return q.Kind == model.QuestionBlocker && q.AnsweredBy == model.AnsweredByOwner && q.Answer == model.BlockerAccept,
		nil
}

// parkedOnCIHold reports whether paused task waits only on the base checks of an active ci hold, which resolves
// itself when the hold lifts: no question (SCENARIOS GH-72).
func parkedOnCIHold(ctx context.Context, tx *store.Tx, task model.Task) (bool, error) {
	if task.State != model.TaskPaused {
		return false, nil
	}
	waits, err := tx.SuspectWaitsOf(ctx, task.ID)
	if err != nil || len(waits) == 0 {
		return false, err
	}
	if slices.ContainsFunc(waits, func(k string) bool { return !strings.HasPrefix(k, model.HoldCheckKey) }) {
		return false, nil
	}
	holds, err := tx.Holds(ctx, task.Project)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(holds, func(h model.Hold) bool { return h.Kind == model.HoldCI && h.FixTask != "" }), nil
}
