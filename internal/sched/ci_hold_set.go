package sched

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// setCIHold opens the ci hold of the red base head sha on fix, or on a new fix task when fix is empty, in one
// transaction; it returns the fix task the hold points at.
func (s *Scheduler) setCIHold(ctx context.Context, p config.Project, red []string, head forge.BranchHead,
	fix model.TaskID) (model.TaskID, error) {
	title := CIFixTitle + p.Base + ": " + strings.Join(red, ", ")
	held := fix
	taskTitle, text := title, title+CIFixGuide
	var cause model.FixCause
	if fix == "" {
		var err error
		if taskTitle, text, cause, err = s.ciFixTask(ctx, p, title, head.SHA); err != nil {
			return "", fmt.Errorf("set the ci hold of %s: %w", p.Name, err)
		}
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		id := fix
		if id == "" {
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
			if id, err = tx.NextTaskID(ctx, p.Name); err != nil {
				return err
			}
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: taskTitle,
				Prompt: text, OwnerTask: true, FoundBy: model.FoundByCIMain}); err != nil {
				return err
			}
			if err := tx.SetFixCause(ctx, id, cause); err != nil {
				return err
			}
			if _, err := tx.AppendEvent(ctx, fixOriginEvent(p, id, head)); err != nil {
				return err
			}
		}
		_, err := tx.SetHold(ctx, model.Hold{Project: p.Name, Kind: model.HoldCI, Reason: title, FixTask: id,
			BaseSHA: head.SHA})
		held = id
		return err
	})
	if err != nil {
		return "", fmt.Errorf("set the ci hold of %s: %w", p.Name, err)
	}
	return held, nil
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
