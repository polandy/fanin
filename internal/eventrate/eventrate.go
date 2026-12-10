// Package eventrate raises one owner notice when a single event type is appended abnormally often, so a runaway
// writer reaches the owner before it fills the database (SCENARIOS OB-25).
package eventrate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// Interval is how often Run evaluates the rates.
const Interval = time.Minute

// NoteState is the dedup state of the alarm; NoteKey names the type.
const NoteState = "rate-exceeded"

// NoteKey is the dedup key of the alarm on event type typ, shared with the store's write budget (SCENARIOS SQ-23).
func NoteKey(typ model.EventType) string { return "event-rate/" + string(typ) }

// Source is the part of the store a Watcher reads and writes.
type Source interface {
	EventRates(ctx context.Context, since time.Time) ([]store.EventRate, error)
	TopEventSource(ctx context.Context, typ model.EventType, since time.Time) (store.EventTop, error)
	RecordEventRateExceeded(ctx context.Context, detail string) error
}

// Watcher counts events per type over a sliding window and alarms on the types over the threshold. Only one
// goroutine calls Evaluate.
type Watcher struct {
	src   Source
	out   notify.Notifier
	clock clock.Clock
	cfg   config.EventRate
	log   *slog.Logger
	// over holds the types that are over the threshold and already noticed.
	over map[model.EventType]bool
}

// New returns a Watcher; log may be nil.
func New(src Source, out notify.Notifier, clk clock.Clock, cfg config.EventRate, log *slog.Logger) *Watcher {
	if log == nil {
		log = slog.Default()
	}
	return &Watcher{src: src, out: out, clock: clk, cfg: cfg, log: log, over: map[model.EventType]bool{}}
}

// Run evaluates every Interval until ctx ends; a failed evaluation is logged and tried again at the next tick.
func (w *Watcher) Run(ctx context.Context) {
	for {
		if err := w.Evaluate(ctx); err != nil && ctx.Err() == nil {
			w.log.ErrorContext(ctx, "eventrate: evaluation failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.clock.After(Interval):
		}
	}
}

// Evaluate counts the window and raises one notice and one event for each type that just went over the threshold;
// a type stays quiet until its count is back at the threshold or below.
func (w *Watcher) Evaluate(ctx context.Context) error {
	window := w.cfg.Window.Std()
	since := w.clock.Now().Add(-window)
	rates, err := w.src.EventRates(ctx, since)
	if err != nil {
		return fmt.Errorf("eventrate: count events since %s: %w", since.Format(time.RFC3339), err)
	}
	now := map[model.EventType]bool{}
	var errs []error
	for _, r := range rates {
		if r.Count <= w.cfg.MaxPerType {
			continue
		}
		now[r.Type] = true
		if w.over[r.Type] {
			continue
		}
		if err := w.alarm(ctx, r, since, window); err != nil {
			delete(now, r.Type) // try again at the next evaluation
			errs = append(errs, err)
		}
	}
	w.over = now
	return errors.Join(errs...)
}

func (w *Watcher) alarm(ctx context.Context, r store.EventRate, since time.Time, window time.Duration) error {
	src := "no top source"
	top, err := w.src.TopEventSource(ctx, r.Type, since)
	switch {
	case err == nil:
		src = fmt.Sprintf("top source project %s task %s with %d", top.Project, top.TaskID, top.Count)
	case !errors.Is(err, store.ErrNotFound):
		w.log.WarnContext(ctx, "eventrate: read the top source failed", "type", r.Type, "err", err)
	}
	detail := fmt.Sprintf("%s: %d events in %s (limit %d); %s", r.Type, r.Count, window, w.cfg.MaxPerType, src)
	note := notify.Note{Project: top.Project, TaskID: top.TaskID, Text: "event rate exceeded: " + detail,
		Priority: notify.PriorityHigh, Key: NoteKey(r.Type), State: NoteState}
	if err := w.out.Notify(ctx, note); err != nil {
		w.log.ErrorContext(ctx, "eventrate: notice failed", "type", r.Type, "project", top.Project, "task_id", top.TaskID, "err", err)
	}
	if err := w.src.RecordEventRateExceeded(ctx, detail); err != nil {
		return fmt.Errorf("eventrate: record %s over the limit: %w", r.Type, err)
	}
	return nil
}
