package hc

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/screen"
)

// optionSep separates the options claude lists after a question.
const optionSep = " · "

// status turns claude's root state into events (HC-9).
func (o *observer) status(ctx context.Context, l line) error {
	prev := o.state
	o.state = l.root.State
	switch o.state {
	case StatusWorking:
		o.resume = false
		if o.move(ctx, phaseWorking) {
			o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventWorking})
		}
	case StatusBlocked:
		return o.blocked(ctx, l.root)
	case StatusDone, StatusIdle:
		if l.children > 0 || o.phase == phaseIdle || o.phase == phaseBG {
			return nil
		}
		return o.settle(ctx)
	case StatusError:
		if o.phase == phaseIdle && prev == StatusError {
			return nil
		}
		text, err := o.read(ctx)
		if err != nil {
			return err
		}
		o.move(ctx, phaseIdle)
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: screen.LastWords(text), Tail: text})
	}
	return nil
}

// blocked emits each new dialog once; a question's options come from its msg, others' from the screen (HC-10, HC-11).
func (o *observer) blocked(ctx context.Context, rec record) error {
	key := rec.Kind + "\x00" + rec.Msg
	if o.phase == phaseBlocked && key == o.blockKey {
		return nil
	}
	ev := runtime.RunEvent{Type: runtime.RunEventDialog, Dialog: limit(rec.Msg)}
	if rec.Kind == BlockQuestion {
		ev.Options = questionOptions(rec.Msg)
	} else {
		text, err := o.read(ctx)
		if err != nil {
			return err
		}
		if _, opts, ok := screen.ParseDialog(text); ok && len(opts) > 0 {
			ev.Options = opts
		} else {
			ev.Dialog = runtime.DialogUnreadable
		}
	}
	if ev.Dialog == "" {
		ev.Dialog = runtime.DialogUnreadable
	}
	o.move(ctx, phaseBlocked)
	o.blockKey = key
	o.emit(ctx, ev)
	return nil
}

func limit(s string) string {
	if r := []rune(s); len(r) > screen.DialogLimit {
		return string(r[:screen.DialogLimit])
	}
	return s
}

// questionOptions are the labels after a question's last question mark, e.g. "(Red · Green)".
func questionOptions(msg string) []string {
	i := strings.LastIndex(msg, "?")
	if i < 0 {
		return nil
	}
	rest := strings.Trim(msg[i+1:], " ()")
	if rest == "" {
		return nil
	}
	return strings.Split(rest, optionSep)
}

// settle reads a done claude's screen: Enter on unsent input within the grace, a hold on a live footer, else idle.
func (o *observer) settle(ctx context.Context) error {
	text, err := o.read(ctx)
	if err != nil {
		return err
	}
	if o.r.clock.Now().Sub(o.started) < o.r.cfg.ResumeGrace {
		unsent := screen.UnsentInput(text)
		if unsent && o.enters < o.r.cfg.ResumeEnters {
			o.enters++
			o.resume = true
			return o.r.Press(ctx, o.h, KeyEnter)
		}
		if o.enters > 0 && !unsent {
			o.resume = true
			return nil
		}
	}
	o.resume = false
	kind := screen.LiveFooter(text)
	hold := time.Duration(o.r.cfg.MaxBGWaits) * o.r.cfg.StallSlice
	if kind != screen.FooterNone && (o.phase != phaseBG || o.span(o.sinceBeat) < hold) {
		o.checkBeat = o.beat
		if o.move(ctx, phaseBG) {
			o.fp, o.changedBeat = screen.Fingerprint(text), o.beat
			return nil
		}
		if kind == screen.FooterShell {
			o.shellStall(ctx, text)
		}
		return nil
	}
	o.move(ctx, phaseIdle)
	o.bgIdle = kind != screen.FooterNone
	o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: screen.LastWords(text), Tail: text, BGFooter: o.bgIdle})
	return nil
}

// shellStall reports a background shell whose screen has not changed for BGShellWindow (AW-5).
func (o *observer) shellStall(ctx context.Context, text string) {
	if fp := screen.Fingerprint(text); fp != o.fp {
		o.fp, o.changedBeat = fp, o.beat
		return
	}
	if o.span(o.changedBeat) < o.r.cfg.BGShellWindow {
		return
	}
	o.changedBeat = o.beat
	o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallBGShell,
		LastWords: screen.LastWords(text), Tail: text})
}

// tick runs the heartbeat checks: the quiet stall, the footer recheck and a pending resume (HC-12, HC-13, AW-8).
func (o *observer) tick(ctx context.Context) error {
	quiet := time.Duration(o.r.cfg.StallSlices) * o.r.cfg.StallSlice
	switch {
	case o.phase == phaseWorking && o.span(o.activityBeat) >= quiet:
		o.activityBeat = o.beat
		text, err := o.read(ctx)
		if err != nil {
			return err
		}
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallQuiet,
			LastWords: screen.LastWords(text), Tail: text})
	case o.phase == phaseBG && o.span(o.checkBeat) >= o.r.cfg.StallSlice, o.resume:
		return o.settle(ctx)
	}
	return nil
}

// span is the time the heartbeats since beat stand for.
func (o *observer) span(beat int) time.Duration {
	return time.Duration(o.beat-beat) * o.r.cfg.Heartbeat
}

// move sets the phase and reports whether it changed; leaving a wait the owner answered emits answered_in_pane (HC-14).
func (o *observer) move(ctx context.Context, p phase) bool {
	if p == o.phase {
		return false
	}
	old := o.phase
	answered := (old == phaseBlocked || (old == phaseIdle && p == phaseWorking)) && !o.bgIdle &&
		!o.r.promptedSince(o.h, o.waitSince)
	o.phase, o.sinceBeat, o.bgIdle, o.blockKey = p, o.beat, false, ""
	if p == phaseIdle || p == phaseBlocked {
		o.waitSince = o.r.clock.Now()
	}
	if answered {
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventAnsweredInPane})
	}
	return true
}

// read is a screen read retried ReadRetries times, ReadRetryInterval apart.
func (o *observer) read(ctx context.Context) (string, error) {
	for try := 0; ; try++ {
		text, err := o.r.readScreen(ctx, o.h.Pane, ScreenLines)
		if err == nil {
			return text, nil
		}
		if try >= o.r.cfg.ReadRetries {
			return "", fmt.Errorf("%w: %s after %d reads: %w", runtime.ErrUnreachable, o.h.Agent, try+1, err)
		}
		if err := o.r.wait(ctx, o.r.cfg.ReadRetryInterval); err != nil {
			return "", err
		}
	}
}
