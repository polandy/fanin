package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// span is the time from its start to its end.
type span struct{ from, to time.Time }

// wallCredit is the part of run's life its worker_max_wall leaves out: the model quota held it (SCENARIOS GH-65) or
// a drain refused its verify runs and pushes (SCENARIOS WD-39).
func (s *Scheduler) wallCredit(ctx context.Context, run model.Run) (time.Duration, error) {
	drains, err := s.drainSpans(ctx)
	if err != nil {
		return 0, err
	}
	return covered(append(s.quotaWall(run.ID), drains...), run.StartedAt), nil
}

// drainSpans reads from the event log when fanind refused new verify runs and pushes; a drain still on ends now.
func (s *Scheduler) drainSpans(ctx context.Context) ([]span, error) {
	var evs []model.Event
	for _, typ := range []model.EventType{model.EventVerifyHoldStarted, model.EventDrainStarted, model.EventDrainEnded} {
		got, err := s.d.Store.TaskEventsOfType(ctx, "", typ)
		if err != nil {
			return nil, fmt.Errorf("sched: read the %s events for the wall time: %w", typ, err)
		}
		evs = append(evs, got...)
	}
	slices.SortFunc(evs, func(a, b model.Event) int { return cmp.Compare(a.Seq, b.Seq) })
	var out []span
	var from time.Time
	for _, ev := range evs {
		switch ev.Detail {
		case verifyHoldDetail, DrainStartedDetail:
			if from.IsZero() {
				from = ev.At
			}
		case verifyHoldOver, processDrainOver, processDrainExpired:
			if !from.IsZero() {
				out = append(out, span{from, ev.At})
			}
			from = time.Time{}
		}
	}
	if !from.IsZero() {
		out = append(out, span{from, s.d.Clock.Now()})
	}
	return out, nil
}

// covered is the time after since that spans cover, overlaps counted once.
func covered(spans []span, since time.Time) time.Duration {
	slices.SortFunc(spans, func(a, b span) int { return a.from.Compare(b.from) })
	var sum time.Duration
	for _, sp := range spans {
		from := later(sp.from, since)
		if sp.to.After(from) {
			sum += sp.to.Sub(from)
			since = sp.to
		}
	}
	return sum
}
