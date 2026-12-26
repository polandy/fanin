package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// markRedPRs sets RedGate and Running on the open PRs of view v; an unreadable verdict is an error, never "green".
func (s *Scheduler) markRedPRs(ctx context.Context, open []model.OpenPR, v projectView) error {
	ids := make([]model.TaskID, len(open))
	for i, o := range open {
		ids[i] = o.Task
	}
	verdicts, err := s.d.Store.LatestVerdictsOf(ctx, ids)
	if err != nil {
		return fmt.Errorf("sched: read the gate verdicts of the open PRs: %w", err)
	}
	for i, o := range open {
		task := slices.IndexFunc(v.tasks, func(t model.Task) bool { return t.ID == o.Task })
		open[i].RedGate = task >= 0 && v.tasks[task].State == model.TaskGating &&
			verdicts[o.Task].Attrs[model.AttrVerdict] == string(model.VerdictRed)
		open[i].Running = slices.ContainsFunc(v.runs[o.Task], func(r model.Run) bool {
			return r.State == model.RunStarting || r.State == model.RunWorking
		})
	}
	return nil
}

// noteFixLane appends fix_queued once for each lane task that has none.
func (s *Scheduler) noteFixLane(ctx context.Context, p config.Project, in model.LivenessInput) error {
	var lane []model.Task
	for _, t := range in.Tasks {
		if t.FixLane && !t.State.Terminal() {
			lane = append(lane, t)
		}
	}
	if len(lane) == 0 {
		return nil
	}
	ids := make([]model.TaskID, len(lane))
	for i, t := range lane {
		ids[i] = t.ID
	}
	queued, err := s.d.Store.LatestEventsOf(ctx, model.EventFixQueued, ids)
	if err != nil {
		return fmt.Errorf("sched: read the fix_queued events of %s: %w", p.Name, err)
	}
	expedited, err := s.d.Store.LatestEventsOf(ctx, model.EventTaskExpedited, ids)
	if err != nil {
		return fmt.Errorf("sched: read the expedites of %s: %w", p.Name, err)
	}
	for _, t := range lane {
		if _, ok := queued[t.ID]; ok {
			continue
		}
		src := model.FixSourceOwner
		if _, ok := expedited[t.ID]; ok {
			src = model.FixSourceExpedite
		} else if t.OwnerTask {
			src = model.FixSourceCI
		}
		if err := s.appendFixEvent(ctx, p, t.ID, model.EventFixQueued, "joined the fix lane",
			model.Attrs{model.AttrSource: string(src)}); err != nil {
			return err
		}
	}
	return nil
}

// appendFixEvent appends a fix lane event of task id.
func (s *Scheduler) appendFixEvent(ctx context.Context, p config.Project, id model.TaskID, typ model.EventType,
	detail string, attrs model.Attrs) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: p.Name, TaskID: id, Detail: detail, Attrs: attrs})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record %s of %s: %w", typ, id, err)
	}
	return nil
}

// raiseFixBlocks records fix_blocked and asks the owner once for each lane task v blocks, and forgets the project's
// tasks that are no longer blocked; another project's tasks stay (SCENARIOS WD-27, WD-29).
func (s *Scheduler) raiseFixBlocks(ctx context.Context, p config.Project, v model.Liveness) error {
	current := map[model.TaskID]bool{}
	for _, b := range v.FixBlocked {
		current[b.Task] = true
	}
	raised := s.fixBlocked[p.Name]
	if raised == nil {
		raised = map[model.TaskID]model.FixBlockReason{}
		s.fixBlocked[p.Name] = raised
	}
	for id := range raised {
		if !current[id] {
			delete(raised, id)
		}
	}
	if s.startsHeld() {
		return nil // no worker may start: asked once the drain ended, if still blocked (SCENARIOS WD-34)
	}
	for _, b := range v.FixBlocked {
		if raised[b.Task] == b.Reason {
			continue
		}
		if err := s.appendFixEvent(ctx, p, b.Task, model.EventFixBlocked, "fix lane task cannot start: "+string(b.Reason),
			model.Attrs{model.AttrReason: string(b.Reason)}); err != nil {
			return err
		}
		s.logFor(p.Name, b.Task, "").ErrorContext(ctx, "sched: ready fix lane task cannot start", "reason", string(b.Reason))
		if s.d.Owner != nil {
			q := stalledQuestion(p.Name, b.Task, fixBlockedText(b), b.Action, deadlockKeepHint)
			if _, err := s.d.Owner.AskNote(ctx, q); err != nil {
				return fmt.Errorf("sched: ask the owner about the blocked fix lane task %s: %w", b.Task, err)
			}
		}
		raised[b.Task] = b.Reason
		s.d.Stats.StallAlarm()
	}
	return nil
}

func fixBlockedText(b model.FixBlock) string {
	var cause string
	switch b.Reason {
	case model.FixBlockStopHold:
		cause = "a stop hold keeps it from starting"
	case model.FixBlockNoSlot:
		cause = "no physical slot is free"
	case model.FixBlockDepth:
		cause = "it fixes a fix of a running lane task, and only one level is admitted past the lane limit"
	default:
		cause = "the store could not say whether the lane is free"
	}
	return fmt.Sprintf("Fix lane task %s is ready, but %s (%s). Recommended: %s.", b.Task, cause,
		b.Reason, strings.TrimSuffix(b.Action, "."))
}
