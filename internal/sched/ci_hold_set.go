package sched

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// setCIHold opens the ci hold of the red base head sha on fix, or on a new fix task when fix is empty, in one
// transaction; it returns the fix task the hold points at.
func (s *Scheduler) setCIHold(ctx context.Context, p config.Project, red []string, sha string,
	fix model.TaskID) (model.TaskID, error) {
	title := CIFixTitle + p.Base + ": " + strings.Join(red, ", ")
	held := fix
	taskTitle, text := title, title+CIFixGuide
	var cause model.FixCause
	if fix == "" {
		taskTitle, text, cause = s.ciFixTask(ctx, p, title, sha)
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
				Prompt: text, OwnerTask: true}); err != nil {
				return err
			}
			if err := tx.SetFixCause(ctx, id, cause); err != nil {
				return err
			}
		}
		_, err := tx.SetHold(ctx, model.Hold{Project: p.Name, Kind: model.HoldCI, Reason: title, FixTask: id,
			BaseSHA: sha})
		held = id
		return err
	})
	if err != nil {
		return "", fmt.Errorf("set the ci hold of %s: %w", p.Name, err)
	}
	return held, nil
}
