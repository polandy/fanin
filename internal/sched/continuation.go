package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// ResumedReason is the handover reason of a queued task with earlier runs that no resume names (SCENARIOS OA-11).
const ResumedReason = "resumed"

// continued is the continuation of a queued task with earlier runs: its last run and that run's handover.
type continued struct {
	ok bool
	// held is set when a fresh review (SCENARIOS OC-64), a reserve gap scan or the read of the failed CI log (GH-114)
	// holds the task from a worker.
	held     bool
	last     model.Run
	handover prompt.Handover
}

// continuation reads whether a queued task continues its last run; the reason is the latest task_resumed detail.
func (s *Scheduler) continuation(ctx context.Context, p config.Project, task model.Task) (continued, error) {
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil || len(runs) == 0 || task.Shape == model.ShapePlan {
		if err != nil {
			err = fmt.Errorf("sched: read the runs of %s: %w", task.ID, err)
		}
		return continued{}, err
	}
	if held, err := s.gapHeld(ctx, p); held || err != nil {
		return continued{held: held}, err
	}
	evs, err := s.d.Store.Events(ctx, task.ID)
	if err != nil {
		return continued{}, fmt.Errorf("sched: read the events of %s: %w", task.ID, err)
	}
	if startsFresh(runs, evs) {
		return continued{}, nil
	}
	reason, ship := ResumedReason, false
	note := clashNoteOf(evs)
	for _, ev := range evs {
		if ev.Type == model.EventTaskResumed || ev.Type == model.EventAutoResumed {
			reason = cmp.Or(ev.Detail, ResumedReason)
			ship = ev.Attrs[model.AttrKind] == model.ResumeShip
		}
	}
	last := runs[len(runs)-1]
	ho, err := s.handover(ctx, last, reason)
	if err != nil {
		return continued{}, err
	}
	if ship {
		ho.Open = append(ho.Open, fmt.Sprintf(shipNote, p.Base))
	}
	if note != "" {
		ho.Open = append(ho.Open, note)
	}
	if pr := reportedPROf(task, last); pr != 0 && resumedOwnFailure(evs) {
		if s.logRead(task.ID, pr) != nil {
			if !s.logs.awaited(task.ID) {
				s.readAhead(ctx, p, last, pr, func(context.Context) error { return nil })
			}
			return continued{held: true}, nil
		}
		ho.Failures = s.ciDigest(ctx, p, last, pr).Render(digest.MaxBytes)
	}
	s.logFor(p.Name, task.ID, last.ID).InfoContext(ctx, "sched: continuing the last run", "reason", reason)
	return continued{ok: true, last: last, handover: ho}, nil
}

// clashNoteOf is the note of the latest clash recorded for a task, empty when it has none.
func clashNoteOf(evs []model.Event) string {
	for _, ev := range slices.Backward(evs) {
		if ev.Type == model.EventClashDetected && !strings.HasPrefix(ev.Detail, ClashResumedDetail) {
			return ev.Attrs[model.AttrNote]
		}
	}
	return ""
}
