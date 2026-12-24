package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// laneStartNote is the fix_admitted detail of a fix-lane task the fill started.
const laneStartNote = "fix lane task started"

// startable returns the ready tasks of v that a pick may choose: none a picker holds, the quota or a fresh review
// keeps back, or this fill already picked without a start. Every pick reads its tasks here (SCENARIOS OC-72).
func (s *Admission) startable(ctx context.Context, p config.Project, v projectView) ([]model.Task, error) {
	ready, err := s.d.Store.ReadyOf(ctx, v.tasks)
	if err != nil {
		return nil, fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	return slices.DeleteFunc(ready, func(t model.Task) bool {
		_, picking := s.picking[t.ID]
		return picking || s.passed[t.ID] || s.host.quotaSkips(t.ID) || s.host.freshHeld(t.ID)
	}), nil
}

// startPicked begins task in slot unless the quota gate holds it. A start appends fix_admitted with note, if any; a
// task that did not start is passed over for the rest of the fill (SCENARIOS OC-72).
func (s *Admission) startPicked(ctx context.Context, p config.Project, task model.Task, slot int, taken []string,
	note string) (started bool, err error) {
	if started, err = s.host.quotaGate(ctx, p, task); err != nil {
		return false, err
	}
	if started {
		if started, err = s.begin(ctx, p, task, slot, taken); err != nil {
			return false, err
		}
	}
	if !started {
		s.passed[task.ID] = true
		return false, nil
	}
	if note == "" {
		return true, nil
	}
	return true, s.host.appendFixEvent(ctx, p, task.ID, model.EventFixAdmitted, note, nil)
}
