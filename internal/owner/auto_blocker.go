package owner

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// BlockerFixDetail starts the task_resumed detail of fanin's blocker answer. It must not start with ResumeDetail: an
// owner resume reviews the unchanged head again and starts no worker (OC-64).
const BlockerFixDetail = "queued again to fix the review's blockers"

// sameBlockerText is the limit a blocker answered before adds to its question.
const sameBlockerText = "fanin answered this blocker before; the next answer is yours"

// unqueueableWhy is why a blocker answer cannot queue its task.
const unqueueableWhy = "is %s with %d more open questions"

// blockerLine is a line of a blocker question that names one blocker.
var blockerLine = regexp.MustCompile(`^([^\s:]+): `)

// blockerIDs are the blocker IDs a blocker question's lines name after the first.
func blockerIDs(text string) []string {
	var ids []string
	for _, line := range strings.Split(text, "\n")[1:] {
		if m := blockerLine.FindStringSubmatch(line); m != nil {
			ids = append(ids, m[1])
		}
	}
	return ids
}

// blockerLimit refuses a blocker question naming a blocker an earlier fanind decision of the task answered, or none.
func (s *Service) blockerLimit(ctx context.Context, q model.OwnerQuestion) (limitRefusal, error) {
	ids := blockerIDs(q.Question)
	if len(ids) == 0 {
		return limitRefusal{model.LimitClass, "the question names no blocker; the answer is yours"}, nil
	}
	ds, err := s.store.Decisions(ctx, false)
	if err != nil {
		return limitRefusal{}, fmt.Errorf("owner: read the decisions of %s: %w", q.TaskID, err)
	}
	for _, d := range ds {
		if d.TaskID == q.TaskID && d.DecidedBy == model.ActorFanind &&
			slices.ContainsFunc(blockerIDs(d.Question), func(id string) bool { return slices.Contains(ids, id) }) {
			return limitRefusal{model.LimitClass, sameBlockerText}, nil
		}
	}
	return limitRefusal{}, nil
}

// unqueueable says why fanin cannot queue task for a blocker fix; empty means it can. The blocker question itself is
// one of the open ones.
func (s *Service) unqueueable(ctx context.Context, task model.Task) (string, error) {
	qs, err := s.store.TaskQuestions(ctx, task.ID)
	if err != nil {
		return "", fmt.Errorf("owner: read the questions of %s: %w", task.ID, err)
	}
	open := 0
	for _, q := range qs {
		if q.AnsweredAt.IsZero() {
			open++
		}
	}
	return blockerRefusal(ctx, s.store, task, open-1)
}

// blockerRefusal says why fanin must not queue task for a blocker fix, beside others more open questions. A question
// left from an earlier stop outlives it, so the last stop must be the blocker's. Empty means it may.
func blockerRefusal(ctx context.Context, events eventReader, task model.Task, others int) (string, error) {
	if task.State != model.TaskPaused || others > 0 {
		return fmt.Sprintf(unqueueableWhy, task.State, others), nil
	}
	cause, err := lastStopCause(ctx, events, task.ID)
	if err != nil {
		return "", err
	}
	if cause != model.StopBlocker {
		return fmt.Sprintf("last stopped with cause %q, not on a blocker", cause), nil
	}
	return "", nil
}

// answerBlocker records fanin's answer to the blocker question q of a paused task and queues it for a fresh run: the
// scheduler acts on the owner's blocker answer only.
func (s *Service) answerBlocker(ctx context.Context, q model.OwnerQuestion, d Delivery, reason string) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, q.TaskID)
		if err != nil {
			return err
		}
		if err := tx.AnswerQuestion(ctx, q.ID, d.Text, model.AnsweredByFanin); err != nil {
			return err
		}
		open, err := tx.OpenTaskQuestions(ctx, task.ID)
		if err != nil {
			return err
		}
		why, err := blockerRefusal(ctx, tx, task, len(open))
		if err != nil {
			return err
		}
		if why != "" {
			return fmt.Errorf("%w: task %q %s", ErrAutoRefused, task.ID, why)
		}
		if err := queueForFix(ctx, tx, task, withReason(BlockerFixDetail, reason)); err != nil {
			return err
		}
		return recordAutoAnswer(ctx, tx, task, q, d.Text)
	})
	if err != nil {
		return fmt.Errorf("owner: answer blocker question %q of task %q: %w", q.ID, q.TaskID, err)
	}
	return nil
}

// queueForFix cancels task's open run, queues it and appends task_resumed.
func queueForFix(ctx context.Context, tx *store.Tx, task model.Task, detail string) error {
	var runID model.RunID
	run, err := tx.LatestRun(ctx, task.ID)
	switch {
	case err == nil:
		if !run.State.Terminal() {
			runID = run.ID
		}
	case !errors.Is(err, store.ErrNotFound):
		return err
	}
	if err := cancelRun(ctx, tx, task.ID, detail); err != nil {
		return err
	}
	if err := tx.SetTaskState(ctx, task.ID, model.TaskQueued, detail); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: task.Project, TaskID: task.ID,
		RunID: runID, Detail: detail})
	return err
}
