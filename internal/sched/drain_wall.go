package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// span is the time from its start to its end.
type span struct{ from, to time.Time }

// wallCredit is the part of run's life its worker_max_wall leaves out: the model quota held it (SCENARIOS GH-65), a
// drain refused its verify runs and pushes (SCENARIOS WD-39) or it waited for the owner's answer (SCENARIOS WD-43).
// asking says a question of run is still open, so the limit moves with the clock.
func (s *Scheduler) wallCredit(ctx context.Context, run model.Run) (credit time.Duration, asking bool, err error) {
	drains, err := s.drainSpans(ctx)
	if err != nil {
		return 0, false, err
	}
	asked, asking, err := s.askedSpans(ctx, run)
	if err != nil {
		return 0, false, err
	}
	return covered(slices.Concat(s.quotaWall(run.ID), drains, asked), run.StartedAt), asking, nil
}

// waitingKinds are the question kinds a run stops for until the owner answers.
var waitingKinds = []model.QuestionKind{model.QuestionTool, model.QuestionScope, model.QuestionDialog,
	model.QuestionTranscript, model.QuestionPermission}

// askedSpans reads when run waited for the answer to its own questions; one still open ends now and sets open. A
// question the run worked through gives none: a progress event before its end, or, while open, a later heartbeat.
func (s *Scheduler) askedSpans(ctx context.Context, run model.Run) (spans []span, open bool, err error) {
	qs, err := s.d.Store.TaskQuestions(ctx, run.TaskID)
	if err != nil {
		return nil, false, fmt.Errorf("sched: read the questions of task %s for the wall time: %w", run.TaskID, err)
	}
	qs = slices.DeleteFunc(qs, func(q model.OwnerQuestion) bool {
		return q.RunID != run.ID || !slices.Contains(waitingKinds, q.Kind) ||
			(q.Kind == model.QuestionTool && q.Cause == model.StopWorker)
	})
	if len(qs) == 0 {
		return nil, false, nil
	}
	evs, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventProgress)
	if err != nil {
		return nil, false, fmt.Errorf("sched: read the progress of run %s for the wall time: %w", run.ID, err)
	}
	seen, beat, err := s.d.Store.LastSeen(ctx, run.ID)
	if err != nil {
		return nil, false, fmt.Errorf("sched: read the heartbeats of run %s for the wall time: %w", run.ID, err)
	}
	for _, q := range qs {
		sp, live := span{q.AskedAt, q.AnsweredAt}, q.AnsweredAt.IsZero()
		if live {
			sp.to = s.d.Clock.Now()
		}
		if (live && beat && seen.After(q.AskedAt)) || slices.ContainsFunc(evs, func(ev model.Event) bool {
			return ev.RunID == run.ID && !strings.HasPrefix(ev.Detail, model.ProgressStallSparedPrefix) &&
				ev.At.After(sp.from) && ev.At.Before(sp.to)
		}) {
			continue
		}
		spans, open = append(spans, sp), open || live
	}
	return spans, open, nil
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
