package hc

import (
	"context"
	"fmt"
	"regexp"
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
		o.resume, o.pending, o.inputs = false, false, o.r.inputCount(o.h)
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
		ev.Options, ev.AllowText = questionOptions(rec.Msg)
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

// otherWord is the worker's offer of free text in a question.
var otherWord = regexp.MustCompile(`\bOther\b`)

// questionOptions are the labels in the closing "(Red · Green)" group of a question's msg, or after its last question
// mark when it has no group; the text before them stays the question. allowText reports an offer of "Other".
func questionOptions(msg string) (opts []string, allowText bool) {
	msg = strings.TrimSpace(msg)
	rest := ""
	if strings.HasSuffix(msg, ")") {
		if i := strings.LastIndex(msg, "("); i >= 0 {
			rest = msg[i+1 : len(msg)-1]
		}
	} else if i := strings.LastIndex(msg, "?"); i >= 0 {
		rest = msg[i+1:]
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return nil, false
	}
	opts = strings.Split(rest, optionSep)
	if len(opts) < 2 {
		return nil, false
	}
	return opts, otherWord.MatchString(msg[:len(msg)-len(rest)])
}

// settle reads a done claude's screen: Enter on fanin's unsent input, a hold on a live footer, else idle.
func (o *observer) settle(ctx context.Context) error {
	text, err := o.read(ctx)
	if err != nil {
		return err
	}
	if held, err := o.unsent(ctx, text); held || err != nil {
		return err
	}
	o.resume = false
	if o.phase == phaseIdle {
		return nil
	}
	kind := screen.LiveFooter(text)
	hold := time.Duration(o.r.cfg.MaxBGWaits) * o.r.cfg.StallSlice
	if kind != screen.FooterNone && (o.phase != phaseBG || o.span(o.sinceBeat) < hold) {
		o.checkBeat = o.beat
		if o.move(ctx, phaseBG) {
			o.fp, o.changedBeat = screen.Fingerprint(text), o.beat
			return nil
		}
		if fp := screen.Fingerprint(text); fp != o.fp {
			o.fp, o.changedBeat = fp, o.beat
			o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventBackground, Grew: true})
		} else if kind == screen.FooterShell {
			o.shellStall(ctx, text)
		}
		return nil
	}
	o.move(ctx, phaseIdle)
	o.bgIdle = kind != screen.FooterNone
	o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: screen.LastWords(text), Tail: text, BGFooter: o.bgIdle})
	return nil
}

// unsent confirms fanin's last input left the box: Enter on text still in it up to UnsentEnters times, then one
// unsent-input stall; true while it holds the wait (AW-8).
func (o *observer) unsent(ctx context.Context, text string) (bool, error) {
	if n := o.r.inputCount(o.h); n != o.inputs {
		o.inputs, o.pending, o.stuck, o.enters = n, true, false, 0
	}
	if !o.pending {
		return false, nil
	}
	now := o.r.clock.Now()
	if !screen.Unsent(text, o.r.lastSent(o.h)) {
		if o.enters > 0 && now.Sub(o.entered) < o.r.cfg.SubmitGrace {
			o.resume = true
			return true, nil
		}
		o.pending = false
		return false, nil
	}
	if o.enters < o.r.cfg.UnsentEnters {
		o.enters, o.entered, o.resume = o.enters+1, now, true
		err := o.r.Press(ctx, o.h, KeyEnter)
		o.inputs = o.r.inputCount(o.h)
		return true, err
	}
	o.resume = false
	if !o.stuck {
		o.stuck = true
		o.move(ctx, phaseIdle)
		o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallUnsentInput,
			LastWords: screen.LastWords(text), Tail: text, Unsent: true})
	}
	return true, nil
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

// tick runs the heartbeat checks: the quiet stall, the footer recheck and fanin's unconfirmed input (HC-12, HC-13, AW-8).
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
	case o.phase == phaseBG && o.span(o.checkBeat) >= o.r.cfg.StallSlice, o.resume,
		o.phase == phaseIdle && o.r.inputCount(o.h) != o.inputs:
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
