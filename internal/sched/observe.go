package sched

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
)

// The wait before a lost observation starts again: it doubles from ObserveBackoffMin up to ObserveBackoffMax
// (SCENARIOS WD-11).
const (
	ObserveBackoffMin = 10 * time.Second
	ObserveBackoffMax = 5 * time.Minute
)

// The labels of the unknown-status question's options.
const (
	unknownKeepWaiting = "Keep waiting"
	unknownCheckPane   = "I check the pane myself"

	unknownKeepWaitingHint = "the worker stays as it is and fanin keeps observing it"
	unknownCheckPaneHint   = "look at the pane; end the task with fanin task cancel "
)

// observe starts watching w's worker; an observation that cannot start, or a host that is not up, leaves the status
// unknown.
func (s *Scheduler) observe(ctx context.Context, w *watch) {
	if s.watchDown(w) {
		s.park(w)
		return
	}
	if w.cancel != nil {
		w.cancel()
	}
	wctx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.gen++
	gen := w.gen
	w.retryAt = time.Time{}
	log := s.logFor(w.project, w.run.TaskID, w.run.ID)
	h := handle(w.project, w.run)
	ch, err := s.d.Runtime.Observe(wctx, h)
	if err != nil {
		log.ErrorContext(ctx, "sched: status of "+h.Agent+" unknown, no second worker started", "err", err)
		s.lose(w)
		return
	}
	w.streaming = true
	safego.Go(wctx, log, func(c context.Context) { s.relay(c, w, gen, ch) })
}

// relay posts the events of observation gen of w to the loop, then its end.
func (s *Scheduler) relay(ctx context.Context, w *watch, gen int, ch <-chan runtime.RunEvent) {
	// post picks at random between a ready loop and an ended ctx, so a stopped observation must not call it.
	post := func(fn func(context.Context)) {
		if ctx.Err() == nil {
			s.post(ctx, s.current(w, gen, fn))
		}
	}
	for ev := range ch {
		post(func(ctx context.Context) { s.onRunEvent(ctx, w, ev) })
	}
	post(func(context.Context) { s.observeEnded(w) })
}

// current is fn, skipped once a newer observation of w, or its host going down, replaced observation gen.
func (s *Scheduler) current(w *watch, gen int, fn func(context.Context)) func(context.Context) {
	return func(ctx context.Context) {
		if w.gen == gen {
			fn(ctx)
		}
	}
}

// lose marks w's status unknown; without a running observation the next one is due after the backoff.
func (s *Scheduler) lose(w *watch) {
	now := s.d.Clock.Now()
	w.unknown = true
	if w.unknownSince.IsZero() {
		w.unknownSince = now
	}
	if w.streaming || !w.retryAt.IsZero() || w.run.Worker.Agent == "" || w.run.Worker.Pane == "" {
		return
	}
	w.backoff = min(max(2*w.backoff, ObserveBackoffMin), ObserveBackoffMax)
	w.retryAt = now.Add(w.backoff)
}

// found marks w's status known again.
func (w *watch) found() {
	w.unknown, w.unknownSince, w.asked = false, time.Time{}, false
	w.backoff = 0
}

// limitAt is when w's unknown status reaches the project's limit; zero when nothing is due.
func (s *Scheduler) limitAt(w *watch) time.Time {
	p, ok := s.project(w.project)
	if !ok || !w.unknown || w.asked || p.UnknownStatusLimit.Std() <= 0 {
		return time.Time{}
	}
	return w.unknownSince.Add(p.UnknownStatusLimit.Std())
}

// nextObserveWake is the earliest time a watch needs the loop: a retry or the unknown limit; zero when none.
func (s *Scheduler) nextObserveWake() time.Time {
	var next time.Time
	for _, w := range s.watched {
		for _, t := range []time.Time{w.retryAt, s.limitAt(w)} {
			if !t.IsZero() && (next.IsZero() || t.Before(next)) {
				next = t
			}
		}
	}
	return next
}

// retryObservers starts the due observations again and asks the owner about each status unknown past its limit
// (SCENARIOS WD-11).
func (s *Scheduler) retryObservers(ctx context.Context) {
	s.syncHosts(ctx)
	now := s.d.Clock.Now()
	for _, w := range s.watched {
		if at := s.limitAt(w); !at.IsZero() && !now.Before(at) {
			s.askUnknown(ctx, w, now)
		}
		if w.unknown && !w.streaming && !w.retryAt.IsZero() && !now.Before(w.retryAt) {
			s.observe(ctx, w)
		}
	}
}

// askUnknown asks the owner what to do about a worker whose status stayed unknown; no run ends. Without an owner
// channel it only logs.
func (s *Scheduler) askUnknown(ctx context.Context, w *watch, now time.Time) {
	w.asked = true
	log := s.logFor(w.project, w.run.TaskID, w.run.ID)
	text := fmt.Sprintf("Project %s: the status of worker %s (task %s, slot %d) has been unknown for %s: fanin "+
		"cannot read its pane. fanin keeps trying and ends no run on it. Check the pane, or cancel the task.",
		w.project, w.run.Worker.Agent, w.run.TaskID, w.run.Slot, now.Sub(w.unknownSince).Round(time.Minute))
	log.ErrorContext(ctx, "sched: worker status unknown past its limit", "agent", w.run.Worker.Agent,
		"slot", w.run.Slot, "since", w.unknownSince)
	if s.d.Owner == nil {
		return
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: w.run.TaskID, RunID: w.run.ID, Project: w.project,
		Kind: model.QuestionTool, Cause: model.StopWorker, Question: text,
		Options: []model.Option{
			{Label: unknownKeepWaiting, Description: unknownKeepWaitingHint},
			{Label: unknownCheckPane, Description: unknownCheckPaneHint + string(w.run.TaskID)},
		}}
	if _, err := s.d.Owner.AskWith(ctx, q, nil); err != nil {
		w.asked = false
		s.fail(ctx, fmt.Errorf("sched: ask the owner about the unknown status of run %s: %w", w.run.ID, err))
	}
}
