package sched

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// CIAdoptionUnrecordedLog is logged when the adoption of a fix task cannot be written; the hold stands and never
// replaces that task by itself.
const CIAdoptionUnrecordedLog = "sched: ci hold set, but the adoption of its fix task is not recorded"

// setCIHold opens the ci hold of the red base head on fix, or on a new fix task with the digest d of the head's failed
// log when fix is empty, in one transaction; it returns the fix task the hold points at. A task it did not create gets
// an event that names it as adopted; that write comes after the hold and its failure is only logged.
func (s *Scheduler) setCIHold(ctx context.Context, p config.Project, red []string, head forge.BranchHead,
	fix model.TaskID, d digest.Digest) (model.TaskID, error) {
	title := CIFixTitle + p.Base + ": " + strings.Join(red, ", ")
	held, hold, created := fix, "", false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		id := fix
		created = false
		if id == "" {
			_, _, cause := ciFixTask(title, d)
			m, dup, err := tx.LaneMatch(ctx, p.Name, "", cause)
			if err != nil {
				return err
			}
			if dup {
				id = m.Task
			}
		}
		if id == "" {
			var err error
			if id, err = newCIFix(ctx, tx, p, title, d, head); err != nil {
				return err
			}
			created = true
		}
		var err error
		hold, err = tx.SetHold(ctx, model.Hold{Project: p.Name, Kind: model.HoldCI, Reason: title, FixTask: id,
			BaseSHA: head.SHA})
		held = id
		return err
	})
	if err != nil {
		return "", fmt.Errorf("set the ci hold of %s: %w", p.Name, err)
	}
	if created {
		return held, nil
	}
	if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return appendFixReused(ctx, tx, p.Name, held, "", held, strings.Join(red, ", "), model.Attrs{model.AttrHoldID: hold})
	}); err != nil {
		s.logFor(p.Name, held, "").WarnContext(ctx, CIAdoptionUnrecordedLog, "hold", hold, "err", err)
	}
	return held, nil
}

// newCIFix queues the fix task titled title of the red base head with the digest d of its failed log.
func newCIFix(ctx context.Context, tx *store.Tx, p config.Project, title string, d digest.Digest,
	head forge.BranchHead) (model.TaskID, error) {
	id, err := tx.NextTaskID(ctx, p.Name)
	if err != nil {
		return "", err
	}
	title, text, cause := ciFixTask(title, d)
	if err := tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: title,
		Prompt: text, OwnerTask: true, FoundBy: model.FoundByCIMain}); err != nil {
		return "", err
	}
	if err := tx.SetFixCause(ctx, id, cause); err != nil {
		return "", err
	}
	_, err = tx.AppendEvent(ctx, fixOriginEvent(p, id, head))
	return id, err
}

// fixOriginEvent records which merge turned the base branch red: the PR number the head's headline names, else the
// commit alone (SCENARIOS UI-30).
func fixOriginEvent(p config.Project, id model.TaskID, head forge.BranchHead) model.Event {
	attrs := model.Attrs{model.AttrHead: head.SHA}
	detail := fmt.Sprintf("fixes red %s at %s", p.Base, head.SHA[:min(len(head.SHA), model.ShortSHA)])
	if pr, ok := model.TitlePR(head.Title); ok {
		attrs[model.AttrPR] = strconv.Itoa(pr)
		detail = fmt.Sprintf("fixes red %s after #%d", p.Base, pr)
	}
	return model.Event{Type: model.EventFixOrigin, Project: p.Name, TaskID: id, Detail: detail, Attrs: attrs}
}
