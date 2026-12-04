package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// relayBatch is how many events one read takes; relayRetry is the wait after a failed read.
const (
	relayBatch = 100
	relayRetry = 30 * time.Second
)

// EventSource is the part of the store a Relay reads.
type EventSource interface {
	EventsAfter(ctx context.Context, seq int64, limit int) ([]model.Event, error)
	LastEventSeq(ctx context.Context) (int64, error)
	Changed() <-chan struct{}
	OpenTaskQuestion(ctx context.Context, task model.TaskID) (model.OwnerQuestion, error)
}

// Relay turns the owner events of the store into notes: a failed task, a task that needs the owner, a PR ready
// for go and a hold set or lifted. A new question is noted by the owner service itself.
type Relay struct {
	src    EventSource
	out    Notifier
	clock  clock.Clock
	log    *slog.Logger
	cursor int64
}

// NewRelay returns a Relay that starts after the newest event; log may be nil.
func NewRelay(ctx context.Context, src EventSource, out Notifier, log *slog.Logger, opts ...Option) (*Relay, error) {
	if log == nil {
		log = slog.Default()
	}
	last, err := src.LastEventSeq(ctx)
	if err != nil {
		return nil, fmt.Errorf("notify: read the newest event: %w", err)
	}
	return &Relay{src: src, out: out, clock: newOptions(opts).clock, log: log, cursor: last}, nil
}

// Run notes each new owner event until ctx ends.
func (r *Relay) Run(ctx context.Context) {
	for {
		changed := r.src.Changed()
		wait := (<-chan time.Time)(nil)
		if err := r.drain(ctx); err != nil && ctx.Err() == nil {
			r.log.ErrorContext(ctx, "notify: relay read failed; retrying", "err", err)
			wait = r.clock.After(relayRetry)
		}
		select {
		case <-changed:
		case <-wait:
		case <-ctx.Done():
			return
		}
	}
}

func (r *Relay) drain(ctx context.Context) error {
	for {
		evs, err := r.src.EventsAfter(ctx, r.cursor, relayBatch)
		if err != nil {
			return fmt.Errorf("notify: read events after %d: %w", r.cursor, err)
		}
		for _, ev := range evs {
			n, ok, err := r.note(ctx, ev)
			if err != nil {
				return err
			}
			if ok {
				if err := r.out.Notify(ctx, n); err != nil {
					r.log.ErrorContext(ctx, "notify: relay note failed", "task_id", ev.TaskID, "project", ev.Project, "err", err)
				}
			}
			r.cursor = ev.Seq
		}
		if len(evs) < relayBatch {
			return nil
		}
	}
}

// StateNeedsOwner is the state of a note about a task that needs the owner.
const StateNeedsOwner = string(model.TaskNeedsOwner)

// TaskKey is the dedup key of the notes about one task.
func TaskKey(id model.TaskID) string { return "task/" + string(id) }

// QuestionState is the dedup state of the note about question id.
func QuestionState(id string) string { return "question:" + id }

// States of the open items a relay note is about.
const (
	stateFailed     = string(model.TaskFailed)
	stateNeedsOwner = StateNeedsOwner
	stateReady      = "ready"
	stateHoldSet    = "hold_set"
	stateHoldLifted = "hold_lifted"
)

func (r *Relay) note(ctx context.Context, ev model.Event) (Note, bool, error) {
	n := Note{Project: ev.Project, TaskID: ev.TaskID, Text: ev.Detail}
	taskKey := TaskKey(ev.TaskID)
	switch ev.Type {
	case model.EventTaskState:
		switch ev.To {
		case model.TaskFailed:
			n.Priority, n.Key, n.State = PriorityHigh, taskKey, stateFailed
			if n.Text == "" {
				n.Text = "task failed"
			}
			return n, true, nil
		case model.TaskNeedsOwner:
			if _, err := r.src.OpenTaskQuestion(ctx, ev.TaskID); err == nil {
				return Note{}, false, nil
			} else if !errors.Is(err, store.ErrNotFound) {
				return Note{}, false, fmt.Errorf("notify: read the open question of task %s: %w", ev.TaskID, err)
			}
			n.Priority, n.Key, n.State = PriorityHigh, taskKey, stateNeedsOwner
			if n.Text == "" {
				n.Text = "task needs you"
			}
			return n, true, nil
		}
	case model.EventGateVerdict:
		rest, ok := strings.CutPrefix(ev.Detail, model.ReadyVerdictPrefix)
		if !ok {
			return Note{}, false, nil
		}
		n.Priority, n.Key, n.State = PriorityDefault, taskKey, stateReady
		if ref, verdict, found := strings.Cut(rest, ": "); found {
			n.Text = fmt.Sprintf("PR %s is ready for your go: %s", ref, verdict)
		} else {
			n.Text = fmt.Sprintf("PR %s is ready for your go", rest)
		}
		return n, true, nil
	case model.EventHoldSet, model.EventHoldLifted:
		return holdNote(ev, n), true, nil
	}
	return Note{}, false, nil
}

// holdNote words a hold event, whose detail is "<kind> hold <id>: <reason>" or "<kind> hold <id> lifted[: <why>]".
func holdNote(ev model.Event, n Note) Note {
	f := strings.Fields(ev.Detail)
	kind, id := "", ""
	if len(f) >= 3 {
		kind, id = f[0], strings.TrimSuffix(f[2], ":")
	}
	n.Key = "hold/" + ev.Project + "/" + id
	if ev.Type == model.EventHoldSet {
		n.Priority, n.State = PriorityHigh, stateHoldSet
		n.Text = kind + " hold set"
		if _, reason, ok := strings.Cut(ev.Detail, id+": "); ok {
			n.Text += ": " + reason
		}
		return n
	}
	n.Priority, n.State = PriorityLow, stateHoldLifted
	n.Text = kind + " hold lifted"
	if _, why, ok := strings.Cut(ev.Detail, "lifted: "); ok {
		n.Text += ": " + why
	}
	return n
}
