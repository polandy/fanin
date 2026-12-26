package hc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
)

// errStop ends an observation whose last event is out, or whose ctx ended.
var errStop = errors.New("hc: observation ended")

// phase is what the observer last made of the terminal.
type phase int

const (
	phaseNone phase = iota
	phaseWorking
	// phaseBG is a done claude held back while its footer names live background work (AW-11).
	phaseBG
	phaseIdle
	phaseBlocked
)

// observer follows one terminal's event stream; it runs in one goroutine and keeps no ctx.
type observer struct {
	r     *Runtime
	h     runtime.RunHandle
	ch    chan runtime.RunEvent
	phase phase
	// state is claude's last root state word.
	state string
	// beat counts heartbeats; the stall and footer windows are measured in them, the *Beat fields mark when.
	beat, activityBeat, sinceBeat, checkBeat, changedBeat int
	fp                                                    string
	waitSince                                             time.Time
	bgIdle                                                bool
	blockKey                                              string
	// block is the root record of the open dialog, dialog the pages it showed so far.
	block  record
	dialog runtime.DialogCheck
	// inputs is the input count last seen; pending says fanin's last input is not yet seen sent (AW-8).
	inputs         int
	pending, stuck bool
	enters         int
	entered        time.Time
	resume         bool
	floor          int
	fails          int
	lastErr        error
	// ack follows whether the worker acknowledged fanin's last paste (AW-62).
	ack runtime.AckCheck
}

// Observe follows the run's terminal through `hc events` until it is gone, hc stays unreadable or ctx ends (HC-9..HC-16).
func (r *Runtime) Observe(ctx context.Context, h runtime.RunHandle) (<-chan runtime.RunEvent, error) {
	if h.Pane == "" {
		return nil, fmt.Errorf("%w: RunHandle.Pane is empty for agent %q; nothing to observe", runtime.ErrInvalidSpec, h.Agent)
	}
	o := &observer{r: r, h: h, ch: make(chan runtime.RunEvent), pending: true,
		ack: runtime.AckCheck{Acks: r.cfg.Acks, Wait: r.cfg.AckWait}}
	safego.Go(ctx, r.logger, o.run)
	return o.ch, nil
}

// run reopens the stream after each end, ReadRetryInterval apart, until ReadRetries ends in a row (HC-15).
func (o *observer) run(ctx context.Context) {
	defer close(o.ch)
	for {
		err := o.stream(ctx)
		if errors.Is(err, errStop) || ctx.Err() != nil {
			return
		}
		o.fails++
		o.lastErr = err
		o.r.logger.WarnContext(ctx, "hc events ended", "task_id", o.h.TaskID, "run_id", o.h.RunID, "project", o.h.Project,
			"terminal", o.h.Pane, "fails", o.fails, "error", err)
		if o.fails > o.r.cfg.ReadRetries {
			o.giveUp(ctx)
			return
		}
		if o.r.wait(ctx, o.r.cfg.ReadRetryInterval) != nil {
			return
		}
	}
}

// stream reads one `hc events` stream until it ends, falls silent for HeartbeatMiss or a line stops the observation.
func (o *observer) stream(ctx context.Context) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines, err := o.r.streamer.Stream(sctx, eventsCmd(o.h.Pane))
	if err != nil {
		return fmt.Errorf("cannot open the events of terminal %s: %w", o.h.Pane, err)
	}
	miss := o.r.cfg.HeartbeatMiss
	last := o.r.clock.Now()
	alive := o.r.clock.After(miss)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-alive:
			silent := o.r.clock.Now().Sub(last)
			if silent >= miss {
				return fmt.Errorf("the events of terminal %s were silent for %s", o.h.Pane, silent)
			}
			alive = o.r.clock.After(miss - silent)
		case text, ok := <-lines:
			if !ok {
				return fmt.Errorf("the events of terminal %s ended", o.h.Pane)
			}
			last = o.r.clock.Now()
			if err := o.line(ctx, text); err != nil {
				return err
			}
		}
	}
}

// line handles one events line; a failure is emitted as unreachable and stops the observation.
func (o *observer) line(ctx context.Context, text string) error {
	l, err := parse(text)
	if err != nil {
		o.fail(ctx, err)
		return errStop
	}
	if l.kind != lineHeartbeat && l.kind != lineMissed && !l.snapshot && l.seq <= o.floor {
		return nil
	}
	switch l.kind {
	case lineHeartbeat:
		o.beat++
		err = o.tick(ctx)
	case lineGone:
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventGone})
		return errStop
	case lineEnd:
		return fmt.Errorf("hc lost terminal %s or restarted", o.h.Pane)
	case lineActivity:
		o.activityBeat = o.beat
	case lineStatus:
		if l.snapshot {
			o.floor, o.fails = l.seq, 0
		}
		o.activityBeat = o.beat
		if l.reported {
			err = o.status(ctx, l)
		}
	}
	if err != nil {
		if !errors.Is(err, errStop) {
			o.fail(ctx, err)
		}
		return errStop
	}
	return nil
}

// giveUp ends an observation whose stream stayed unreadable: gone when hc says so, else unreachable.
func (o *observer) giveUp(ctx context.Context) {
	t, err := o.r.get(ctx, o.h.Pane)
	switch {
	case hcKind(err) == kindNotFound || (err == nil && t.State == StateFinished):
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventGone})
	case err != nil:
		o.fail(ctx, fmt.Errorf("events unreadable after %d tries (%w), hc get failed: %w", o.fails, o.lastErr, err))
	default:
		o.fail(ctx, fmt.Errorf("events unreadable after %d tries: %w", o.fails, o.lastErr))
	}
}

// fail emits the unreachable event that ends the observation.
func (o *observer) fail(ctx context.Context, err error) {
	if !errors.Is(err, runtime.ErrUnreachable) && !errors.Is(err, runtime.ErrPromptRefused) {
		err = fmt.Errorf("%w: terminal %s of %s; check hc on its host: %w", runtime.ErrUnreachable, o.h.Pane, o.h.Agent, err)
	}
	o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventUnreachable, Err: err})
}

func (o *observer) emit(ctx context.Context, ev runtime.RunEvent) {
	ev.Status, ev.At = o.state, o.r.clock.Now()
	ev.Quota = runtime.QuotaNotice(ev)
	select {
	case o.ch <- ev:
	case <-ctx.Done():
	}
}
