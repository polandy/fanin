package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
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
	stateUndriven   = string(model.EventUndriven)
	// limitStateSuffix ends the state of a note about a limit that was hit.
	limitStateSuffix = ":limit"
)

// RepairCommand is the command an undriven note names; the task id follows (SCENARIOS WD-31).
const RepairCommand = "fanin task repair "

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
		text, ok, err := readyText(ev)
		if err != nil || !ok {
			return Note{}, false, err
		}
		n.Priority, n.Key, n.State, n.Text = PriorityDefault, taskKey, stateReady, text
		return n, true, nil
	case model.EventHoldSet, model.EventHoldLifted:
		n, err := holdNote(ev, n)
		return n, err == nil, err
	case model.EventUndriven:
		n.Priority, n.Key, n.State = PriorityHigh, taskKey, stateUndriven
		n.Text = ev.Detail + "; repair: " + RepairCommand + string(ev.TaskID)
		return n, true, nil
	}
	return Note{}, false, nil
}

// readyText words the note of a gate_verdict that waits for the owner's go; ok is false for any other verdict.
func readyText(ev model.Event) (string, bool, error) {
	if len(ev.Attrs) == 0 {
		ref, verdict, ok := legacyReady(ev.Detail)
		return readyLine(ref, verdict), ok, nil
	}
	if ev.Attrs[model.AttrReady] != model.AttrTrue {
		return "", false, nil
	}
	raw := ev.Attrs[model.AttrPR]
	pr, err := strconv.Atoi(raw)
	if err != nil || pr < 1 {
		return "", false, fmt.Errorf("%w: gate_verdict of task %s has %s %q; use a whole number of 1 or more",
			model.ErrInvalidAttrs, ev.TaskID, model.AttrPR, raw)
	}
	summary := ev.Attrs[model.AttrSummary]
	if ev.Attrs[model.AttrGate] != "" {
		summary = ev.Detail
	}
	return readyLine("#"+raw, summary), true, nil
}

func readyLine(ref, verdict string) string {
	if verdict == "" {
		return fmt.Sprintf("PR %s is ready for your go", ref)
	}
	return fmt.Sprintf("PR %s is ready for your go: %s", ref, verdict)
}

// legacyReady reads the PR reference and verdict of a gate_verdict detail written before attrs; ok is false when
// the detail is no ready line.
func legacyReady(detail string) (ref, verdict string, ok bool) {
	rest, ok := strings.CutPrefix(detail, model.ReadyVerdictPrefix)
	if !ok {
		return "", "", false
	}
	if ref, verdict, found := strings.Cut(rest, ": "); found {
		return ref, verdict, true
	}
	return rest, "", true
}

// holdNote words a hold event from its attrs.
func holdNote(ev model.Event, n Note) (Note, error) {
	kind, id, reason := "", "", ""
	if len(ev.Attrs) == 0 {
		kind, id, reason = legacyHold(ev)
	} else {
		kind, id, reason = ev.Attrs[model.AttrHoldKind], ev.Attrs[model.AttrHoldID], ev.Attrs[model.AttrReason]
		if kind == "" || id == "" {
			return Note{}, fmt.Errorf("%w: %s event of project %s has %s %q and %s %q; both need a value",
				model.ErrInvalidAttrs, ev.Type, ev.Project, model.AttrHoldKind, kind, model.AttrHoldID, id)
		}
	}
	n.Key = "hold/" + ev.Project + "/" + id
	if ev.Type == model.EventHoldSet {
		n.Priority, n.State = PriorityHigh, stateHoldSet
		n.Text = kind + " hold set"
	} else {
		n.Priority, n.State = PriorityLow, stateHoldLifted
		n.Text = kind + " hold lifted"
	}
	if reason != "" {
		n.Text += ": " + reason
	}
	return n, nil
}

// legacyHold reads the kind, id and reason of a hold event detail written before attrs: "<kind> hold <id>: <reason>"
// or "<kind> hold <id> lifted[: <why>]".
func legacyHold(ev model.Event) (kind, id, reason string) {
	f := strings.Fields(ev.Detail)
	if len(f) >= 3 {
		kind, id = f[0], strings.TrimSuffix(f[2], ":")
	}
	if ev.Type == model.EventHoldSet {
		_, reason, _ = strings.Cut(ev.Detail, id+": ")
		return kind, id, reason
	}
	_, reason, _ = strings.Cut(ev.Detail, "lifted: ")
	return kind, id, reason
}

// Questions adapts N to the owner's question port: one high-priority note per new owner question and limit hit.
type Questions struct{ N Notifier }

// NotifyQuestion sends the note about the stored question id of project.
func (q Questions) NotifyQuestion(ctx context.Context, project, id string, oq model.OwnerQuestion) error {
	return q.send(ctx, project, oq, QuestionState(id))
}

// NotifyLimit sends the note that a limit on self-help left question id to the owner; its state differs from the
// question's own, so the dedup keeps it.
func (q Questions) NotifyLimit(ctx context.Context, project, id string, oq model.OwnerQuestion) error {
	return q.send(ctx, project, oq, QuestionState(id)+limitStateSuffix)
}

func (q Questions) send(ctx context.Context, project string, oq model.OwnerQuestion, state string) error {
	return q.N.Notify(ctx, Note{Project: project, TaskID: oq.TaskID, Text: oq.Question, Priority: PriorityHigh,
		Key: TaskKey(oq.TaskID), State: state})
}
