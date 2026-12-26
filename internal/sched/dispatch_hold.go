package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// consumePause clears a pending pause before the project's next worker of task and stops the project (FP-2).
func (s *Admission) consumePause(ctx context.Context, p config.Project, task model.Task) (bool, error) {
	paused := false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		paused, err = consumePauseOf(ctx, tx, p, task)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("sched: consume the pause of %s: %w", p.Name, err)
	}
	if paused {
		s.host.stoppedProjects()[p.Name] = true
		s.logFor(p.Name, "", "").InfoContext(ctx, "sched: paused before the next worker")
	}
	return paused, nil
}

// HoldPassedDetail leads the detail of hold_passed; the ci hold's id follows (SCENARIOS MG-8).
const HoldPassedDetail = "expedited fix lane task starts past ci hold "

// dispatchHold is the hold that keeps a fresh worker from task t: an expedited fix-lane task passes every ci hold, and
// its first pass is logged and recorded (SCENARIOS MG-8). The caller names the project in an error.
func (s *Admission) dispatchHold(ctx context.Context, p config.Project, t model.Task) (model.Hold, bool, error) {
	h, held, err := s.d.Store.DispatchHold(ctx, p.Name, t.ID)
	if err != nil {
		return model.Hold{}, false, err
	}
	if !held || h.Kind != model.HoldCI || !t.FixLane {
		return h, held, nil
	}
	if _, err := s.d.Store.LastTaskEvent(ctx, t.ID, model.EventTaskExpedited); errors.Is(err, store.ErrNotFound) {
		return h, true, nil
	} else if err != nil {
		return model.Hold{}, false, fmt.Errorf("sched: read the expedite of %s: %w", t.ID, err)
	}
	stop, stopped, err := s.d.Store.DispatchHoldThrough(ctx, p.Name, t.ID, true)
	if err != nil {
		return model.Hold{}, false, err
	}
	if stopped {
		return stop, true, nil
	}
	return model.Hold{}, false, s.notePassed(ctx, p, t.ID, h)
}

// notePassed appends hold_passed for task id past ci hold h and logs it, once per task.
func (s *Admission) notePassed(ctx context.Context, p config.Project, id model.TaskID, h model.Hold) error {
	// Every step asks again, so a pass already recorded opens no transaction (SCENARIOS SQ-51).
	_, err := s.d.Store.LastTaskEvent(ctx, id, model.EventHoldPassed)
	if err == nil {
		return nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("sched: read task %s passing hold %s: %w", id, h.ID, err)
	}
	added := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.LastTaskEvent(ctx, id, model.EventHoldPassed); !errors.Is(err, store.ErrNotFound) {
			return err
		}
		added = true
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHoldPassed, Project: p.Name, TaskID: id,
			Detail: HoldPassedDetail + h.ID})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record task %s passing hold %s: %w", id, h.ID, err)
	}
	if added {
		s.logFor(p.Name, id, "").InfoContext(ctx, "sched: "+HoldPassedDetail+h.ID, "hold", h.ID, "reason", h.Reason)
	}
	return nil
}

// heldDetail is the log line of a task hold h keeps from a fresh worker.
func heldDetail(h model.Hold) string {
	if h.Kind == model.HoldStop {
		return StopHeldDetail
	}
	return CIHeldDetail
}

// hookHold is the kind of hold p's post-merge hook keeps and what it stops, for the failed detail (SCENARIOS MG-9).
func hookHold(p config.Project) (model.HoldKind, string) {
	if p.PostMergeFail == config.PostMergeFailStopAll {
		return model.HoldStop, "merging and new workers"
	}
	return model.HoldMerge, "merging"
}

// heldBack reports whether its host (RH-31, LD-14), hold or a branch wait (SP-36, SP-37) keeps task t from a fresh
// worker.
func (s *Admission) heldBack(ctx context.Context, p config.Project, t model.Task,
	hold func(context.Context, config.Project, model.Task) (model.Hold, bool, error)) (bool, error) {
	if why, err := s.d.startHold(ctx, p, t); err != nil || why != "" {
		return why != "", err
	}
	_, held, err := hold(ctx, p, t)
	if err != nil {
		return false, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	if held {
		return true, nil
	}
	return s.host.branchWait(ctx, p, t)
}
