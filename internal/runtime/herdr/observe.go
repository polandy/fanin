package herdr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/screen"
	"github.com/polandy/fanin/internal/safego"
)

// The observe limits (see SCENARIOS AW-3 to AW-8).
const (
	DefaultPollInterval      = 30 * time.Second
	DefaultReadRetries       = 3
	DefaultReadRetryInterval = 30 * time.Second
	DefaultStallSlice        = 300 * time.Second
	DefaultStallSlices       = 3
	DefaultBGShellWindow     = 20 * time.Minute
	DefaultMaxBGWaits        = 50
	DefaultUnsentEnters      = 2
	DefaultSubmitGrace       = 120 * time.Second
	// PaneLines is how much of the pane each probe reads; it is the tail an idle or stalled event carries.
	PaneLines = 200
)

var errEmptyPane = errors.New("herdr: pane reads empty")

// phase is what the observer last saw the agent do.
type phase int

const (
	phaseNone phase = iota
	phaseWorking
	phaseBG
	phaseIdle
	phaseBlocked
)

// observation is one Observe's view of a run; only its own goroutine touches it.
type observation struct {
	r      *Runtime
	h      runtime.RunHandle
	ch     chan<- runtime.RunEvent
	status string
	phase  phase
	since  time.Time
	// waitSince is when the agent last began waiting for input, idle or in a dialog.
	waitSince time.Time
	fp        string
	changed   time.Time
	// dialog is the pages the open dialog showed so far.
	dialog runtime.DialogCheck
	// inputs is the input count last seen; pending says fanin's last input is not yet seen sent (AW-8).
	inputs  int
	pending bool
	stuck   bool
	enters  int
	entered time.Time
	// ack follows whether the worker acknowledged fanin's last paste (AW-62).
	ack runtime.AckCheck
}

// Observe polls herdr and the pane and streams the run's events until ctx ends, the agent is gone or herdr
// stays unreadable (see docs/dev/spec/runtime-herdr.md, Observe).
func (r *Runtime) Observe(ctx context.Context, h runtime.RunHandle) (<-chan runtime.RunEvent, error) {
	if h.Agent == "" || h.Pane == "" {
		return nil, fmt.Errorf("%w: RunHandle needs Agent and Pane to observe, got agent %q, pane %q",
			runtime.ErrInvalidSpec, h.Agent, h.Pane)
	}
	ch := make(chan runtime.RunEvent)
	o := &observation{r: r, h: h, ch: ch, pending: true, ack: runtime.AckCheck{Acks: r.cfg.Acks, Wait: r.cfg.AckWait}}
	safego.Go(ctx, r.logger, func(ctx context.Context) {
		defer close(ch)
		o.run(ctx)
	})
	return ch, nil
}

func (o *observation) run(ctx context.Context) {
	for {
		done, err := o.probe(ctx)
		if err != nil {
			if ctx.Err() == nil {
				o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventUnreachable, Err: err})
			}
			return
		}
		if done || o.r.wait(ctx, o.r.cfg.PollInterval) != nil {
			return
		}
	}
}

// probe reads the status and the pane once; true when the agent is gone.
func (o *observation) probe(ctx context.Context) (bool, error) {
	st, err := retry(ctx, o, "agent get", o.agentStatus)
	if err != nil {
		return false, err
	}
	o.status = st
	if st == StatusGone {
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventGone})
		return true, nil
	}
	text, err := retry(ctx, o, "pane read", o.paneText)
	if err != nil {
		return false, err
	}
	switch st {
	case StatusBlocked:
		return false, o.blocked(ctx, text)
	case StatusWorking:
		o.working(ctx, text)
	default:
		if err := o.idle(ctx, text); err != nil {
			return false, err
		}
	}
	o.acked(ctx, text)
	return false, nil
}

// acked re-sends fanin's last paste once when the worker sent no beat after it for AckWait, and reports a re-send
// that went the same way as one unacknowledged stall; nothing happens while fanin's text is in the box (AW-62).
func (o *observation) acked(ctx context.Context, text string) {
	if o.pending {
		return
	}
	resend := func(ctx context.Context) error { return o.r.Prompt(ctx, o.h, o.r.lastSent(o.h)) }
	if o.ack.Look(ctx, o.h, o.r.clock.Now(), func() (int, time.Time) { return o.r.pasted(o.h) }, resend, o.r.logger) {
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallUnacked,
			LastWords: screen.LastWords(text), Tail: text})
	}
}

func (o *observation) agentStatus(ctx context.Context) (string, error) {
	st, err := o.r.agentState(ctx, o.h.Host, o.h.Agent)
	if err != nil {
		return "", err
	}
	switch st.Status {
	case StatusWorking, StatusBlocked, StatusIdle, StatusDone, StatusGone:
		return st.Status, nil
	}
	return "", fmt.Errorf("%w: herdr calls %s %q; want working, blocked, idle or done", runtime.ErrOddAnswer, o.h.Agent, st.Status)
}

func (o *observation) paneText(ctx context.Context) (string, error) {
	text, err := o.r.readPane(ctx, o.h.Host, o.h.Pane, PaneLines)
	if err == nil && strings.TrimSpace(text) == "" {
		err = fmt.Errorf("%w: pane %s", errEmptyPane, o.h.Pane)
	}
	return text, err
}

// retry reads up to ReadRetries more times, ReadRetryInterval apart; a failed read never counts as a sample (AW-6, AW-7).
func retry[T any](ctx context.Context, o *observation, what string, read func(context.Context) (T, error)) (T, error) {
	for attempt := 0; ; attempt++ {
		v, err := read(ctx)
		if err == nil {
			return v, nil
		}
		if attempt >= o.r.cfg.ReadRetries {
			return v, fmt.Errorf("%w: herdr %s for %s (pane %s) failed %d times; check herdr on the worker host: %w",
				runtime.ErrUnreachable, what, o.h.Agent, o.h.Pane, attempt+1, err)
		}
		o.r.logger.WarnContext(ctx, "herdr read failed, retrying", "task_id", o.h.TaskID, "run_id", o.h.RunID,
			"project", o.h.Project, "agent", o.h.Agent, "pane", o.h.Pane, "read", what, "attempt", attempt+1, "error", err)
		if werr := o.r.wait(ctx, o.r.cfg.ReadRetryInterval); werr != nil {
			return v, werr
		}
	}
}

// move enters p; leaving a dialog, or an idle wait for work, with no fanin input since is answered_in_pane (WA-3).
func (o *observation) move(ctx context.Context, p phase, text string) bool {
	if o.phase == p {
		return false
	}
	answered := o.phase == phaseBlocked || (o.phase == phaseIdle && p == phaseWorking)
	if answered && !o.r.promptedSince(o.h, o.waitSince) {
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventAnsweredInPane})
	}
	now := o.r.clock.Now()
	o.phase, o.since = p, now
	o.fp, o.changed = screen.Fingerprint(text), now
	if p == phaseIdle || p == phaseBlocked {
		o.waitSince = now
	}
	return true
}

func (o *observation) working(ctx context.Context, text string) {
	o.inputs, o.pending = o.r.inputCount(o.h), false
	if o.move(ctx, phaseWorking, text) {
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventWorking})
		return
	}
	o.stall(ctx, text, o.r.cfg.StallSlice*time.Duration(o.r.cfg.StallSlices), runtime.StallQuiet)
}

// stall reports a pane whose fingerprint stayed the same for window, then starts the next window.
func (o *observation) stall(ctx context.Context, text string, window time.Duration, reason runtime.StallReason) {
	now := o.r.clock.Now()
	if fp := screen.Fingerprint(text); fp != o.fp {
		o.fp, o.changed = fp, now
		return
	}
	if now.Sub(o.changed) < window {
		return
	}
	o.changed = now
	o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: reason, LastWords: screen.LastWords(text), Tail: text})
}

func (o *observation) idle(ctx context.Context, text string) error {
	if held, err := o.unsent(ctx, text); held || err != nil {
		return err
	}
	now := o.r.clock.Now()
	kind := screen.LiveFooter(text)
	bgHold := o.r.cfg.StallSlice * time.Duration(o.r.cfg.MaxBGWaits)
	if kind != screen.FooterNone && o.phase != phaseIdle && (o.phase != phaseBG || now.Sub(o.since) < bgHold) {
		if o.move(ctx, phaseBG, text) {
			o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventBackground})
		} else if fp := screen.Fingerprint(text); fp != o.fp {
			o.fp, o.changed = fp, now
			o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventBackground, Grew: true})
		} else if kind == screen.FooterShell {
			o.stall(ctx, text, o.r.cfg.BGShellWindow, runtime.StallBGShell)
		}
		return nil
	}
	if o.move(ctx, phaseIdle, text) {
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: screen.LastWords(text), Tail: text,
			BGFooter: kind != screen.FooterNone})
	}
	return nil
}

// unsent confirms fanin's last input left the box: Enter on text still in it up to UnsentEnters times, then one
// unsent-input stall; true while it holds the wait (AW-8).
func (o *observation) unsent(ctx context.Context, text string) (bool, error) {
	if n := o.r.inputCount(o.h); n != o.inputs {
		o.inputs, o.pending, o.stuck, o.enters = n, true, false, 0
	}
	if !o.pending {
		return false, nil
	}
	now := o.r.clock.Now()
	sent := o.r.lastSent(o.h)
	if !screen.Unsent(text, sent) {
		if o.enters > 0 && now.Sub(o.entered) < o.r.cfg.SubmitGrace {
			return true, nil
		}
		o.pending = false
		return false, nil
	}
	if !screen.Collapsed(text, sent) {
		o.pasteBroken(ctx, text)
		return true, nil
	}
	if o.enters < o.r.cfg.UnsentEnters {
		o.enters, o.entered = o.enters+1, now
		err := o.r.enter(ctx, o.h)
		o.inputs = o.r.inputCount(o.h)
		return true, err
	}
	if !o.stuck {
		o.stuck = true
		o.move(ctx, phaseIdle, text)
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallUnsentInput,
			LastWords: screen.LastWords(text), Tail: text, Unsent: true})
	}
	return true, nil
}

// pasteBroken reports fanin's text only partly in the box once, without an Enter or a second paste (AW-63).
func (o *observation) pasteBroken(ctx context.Context, text string) {
	if o.stuck {
		return
	}
	o.stuck = true
	o.move(ctx, phaseIdle, text)
	o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallPasteBroken,
		LastWords: screen.LastWords(text), Tail: text})
}

// blocked reports the dialog page in text, or submits a last page whose questions all have their answer; a
// page fanin just answered is read again later (AW-9, AW-71, HC-26).
func (o *observation) blocked(ctx context.Context, text string) error {
	if o.move(ctx, phaseBlocked, text) {
		o.dialog = runtime.DialogCheck{}
	} else if o.r.promptedSince(o.h, o.r.clock.Now().Add(-runtime.DialogSettle)) {
		return nil
	}
	p := screen.ParsePage(text)
	ev, submit := o.dialog.Look(p.Key, p.Final, runtime.DialogEvent(p))
	if !submit && ev.Type == "" {
		return nil
	}
	if !submit {
		o.waitSince = o.r.clock.Now()
		o.emit(ctx, ev)
		return nil
	}
	if !o.r.promptedSince(o.h, o.waitSince) {
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventAnsweredInPane})
	}
	return o.r.Press(ctx, o.h, runtime.KeySubmit)
}

func (o *observation) emit(ctx context.Context, ev runtime.RunEvent) {
	ev.Status, ev.At = o.status, o.r.clock.Now()
	ev.Quota = runtime.QuotaNotice(ev)
	select {
	case o.ch <- ev:
	case <-ctx.Done():
	}
}
