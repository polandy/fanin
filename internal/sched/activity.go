package sched

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// sparedProgress appends the progress event of a spared stall, so the stuck budget and the loop count it as
// progress; detail names the reason.
func sparedProgress(project string, run model.Run, detail string) func(context.Context, *store.Tx) error {
	return func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: run.TaskID,
			RunID: run.ID, Detail: detail})
		return err
	}
}

// activity is the newest sign of work of run: its start, its newest progress note, a progress event, a telemetry
// heartbeat (SCENARIOS OB-16), an owner answer or a runtime working event.
func (s *Scheduler) activity(ctx context.Context, run model.Run) (time.Time, error) {
	act := run.StartedAt
	if seen, ok, err := s.d.Store.LastSeen(ctx, run.ID); err != nil {
		return time.Time{}, fmt.Errorf("sched: read the heartbeats of run %s: %w", run.ID, err)
	} else if ok && seen.After(act) {
		act = seen
	}
	if p, ok, err := s.d.Store.RunProgress(ctx, run.ID); err != nil {
		return time.Time{}, fmt.Errorf("sched: read the progress record of run %s: %w", run.ID, err)
	} else if ok && p.At.After(act) {
		act = p.At
	}
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return time.Time{}, err
	}
	for _, ev := range evs {
		if ev.RunID == run.ID && !strings.HasPrefix(ev.Detail, model.ProgressStallSparedPrefix) &&
			(ev.Type == model.EventProgress || ev.Type == model.EventQuestionAnswered) &&
			ev.At.After(act) {
			act = ev.At
		}
	}
	if w := s.watched[run.ID]; w != nil && w.activity.After(act) {
		act = w.activity
	}
	return act, nil
}
