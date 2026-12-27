package owner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// answerSendBack records the Send it back answer d to gated question q and appends owner_sent_back with the owner's
// text and the question's head in one transaction; the scheduler sends the worker back with it. It never gives a go
// (SCENARIOS MG-51).
func (s *Service) answerSendBack(ctx context.Context, q model.OwnerQuestion, d Delivery) error {
	text := strings.TrimSpace(d.Typed)
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, q.TaskID)
		if err != nil {
			return err
		}
		if task.State != model.TaskGating {
			return fmt.Errorf("%w: task %q is %s; %q takes a PR that waits for the go in %s", ErrNotReady, q.TaskID,
				task.State, model.GatedSendBack, model.TaskGating)
		}
		if task.Shape != model.ShapePR {
			return fmt.Errorf("%w: task %q has shape %s; %q sends only a %s task's worker back, answer Go or Leave it",
				ErrNotReady, q.TaskID, task.Shape, model.GatedSendBack, model.ShapePR)
		}
		if err := headCurrent(ctx, tx, q); err != nil {
			return err
		}
		head := q.Head
		if head == "" {
			if head, err = knownHead(ctx, tx, q.TaskID); err != nil {
				return err
			}
		}
		if err := goSince(ctx, tx, q, head); err != nil {
			return err
		}
		if err := mergeCalledSince(ctx, tx, q, head); err != nil {
			return err
		}
		if err := tx.AnswerQuestion(ctx, q.ID, d.Recorded(), model.AnsweredByOwner); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: task.Project, TaskID: q.TaskID,
			Detail: text, Attrs: model.Attrs{model.AttrHead: head}})
		return err
	})
	if err != nil {
		return fmt.Errorf("owner: send back gated question %q of task %q: %w", q.ID, q.TaskID, err)
	}
	return nil
}

// goSince refuses a send back once the owner gave a go for head, or one without a head, after q was asked: the
// loop may already merge on it.
func goSince(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, head string) error {
	evs, err := tx.TaskEventsOfType(ctx, q.TaskID, model.EventOwnerGo)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		if goHead := ev.Attrs[model.AttrHead]; !ev.At.Before(q.AskedAt) && (goHead == "" || goHead == head) {
			return fmt.Errorf("%w: the owner gave the go for head %s of task %q after this question was asked and "+
				"fanin may merge it; cancel the task to stop the merge", ErrNotReady, head, q.TaskID)
		}
	}
	return nil
}

// mergeCalledSince refuses a send back while a forge merge of head that fanind called after q was asked has not
// failed: that call can no longer be stopped.
func mergeCalledSince(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, head string) error {
	called, err := tx.TaskEventsOfType(ctx, q.TaskID, model.EventMergeCalled)
	if err != nil {
		return err
	}
	failed, err := tx.TaskEventsOfType(ctx, q.TaskID, model.EventMergeCallFailed)
	if err != nil {
		return err
	}
	for _, ev := range called {
		if !ev.At.Before(q.AskedAt) && ev.Attrs[model.AttrHead] == head && !failedAfter(failed, ev) {
			return fmt.Errorf("%w: fanind is merging head %s of task %q and that merge can no longer be stopped; "+
				"if it fails, Send it back is taken again", ErrNotReady, head, q.TaskID)
		}
	}
	return nil
}

// failedAfter reports whether one of the merge_call_failed events failed is of call's head and came after it.
func failedAfter(failed []model.Event, call model.Event) bool {
	for _, f := range failed {
		if f.Seq > call.Seq && f.Attrs[model.AttrHead] == call.Attrs[model.AttrHead] {
			return true
		}
	}
	return false
}

// sentBackSince reports whether the owner sent task id's PR back at or after at.
func sentBackSince(ctx context.Context, tx *store.Tx, id model.TaskID, at time.Time) (bool, error) {
	evs, err := tx.TaskEventsOfType(ctx, id, model.EventOwnerSentBack)
	if err != nil {
		return false, err
	}
	for _, ev := range evs {
		if !ev.At.Before(at) {
			return true, nil
		}
	}
	return false, nil
}

// knownHead is the head of task id's last gate turn, else of its newest verdict; none is ErrNotReady.
func knownHead(ctx context.Context, tx *store.Tx, id model.TaskID) (string, error) {
	gated, verdict, err := tx.PRHeads(ctx, id)
	if err != nil {
		return "", err
	}
	if head := cmp.Or(gated, verdict); head != "" {
		return head, nil
	}
	return "", fmt.Errorf("%w: task %q has no known PR head to send back; fanin gates the PR first", ErrNotReady, id)
}

// checkSentBack refuses a go while the PR head of task id is one the owner ever sent back: the gate of the worker's
// new head asks again (SCENARIOS MG-52). Unknown heads after a send back refuse too.
func checkSentBack(ctx context.Context, tx *store.Tx, id model.TaskID) error {
	evs, err := tx.TaskEventsOfType(ctx, id, model.EventOwnerSentBack)
	if err != nil || len(evs) == 0 {
		return err
	}
	gated, verdict, err := tx.PRHeads(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	cur := cmp.Or(gated, verdict)
	for _, ev := range evs {
		if back := ev.Attrs[model.AttrHead]; cur == "" || cur == back {
			return fmt.Errorf("%w: the owner sent head %s of task %q back to its worker; fanin gates the new head and "+
				"asks for the go again when it is green", ErrNotReady, back, id)
		}
	}
	return nil
}
