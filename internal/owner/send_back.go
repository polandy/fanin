package owner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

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
		if err := headCurrent(ctx, tx, q); err != nil {
			return err
		}
		head := q.Head
		if head == "" {
			if head, err = knownHead(ctx, tx, q.TaskID); err != nil {
				return err
			}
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

// checkSentBack refuses a go while the PR head of task id is the one the owner sent back: the gate of the worker's
// new head asks again (SCENARIOS MG-52). Unknown heads after a send back refuse too.
func checkSentBack(ctx context.Context, tx *store.Tx, id model.TaskID) error {
	evs, err := tx.TaskEventsOfType(ctx, id, model.EventOwnerSentBack)
	if err != nil || len(evs) == 0 {
		return err
	}
	back := evs[len(evs)-1].Attrs[model.AttrHead]
	gated, verdict, err := tx.PRHeads(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if cur := cmp.Or(gated, verdict); cur == "" || cur == back {
		return fmt.Errorf("%w: the owner sent head %s of task %q back to its worker; fanin gates the new head and "+
			"asks for the go again when it is green", ErrNotReady, back, id)
	}
	return nil
}
