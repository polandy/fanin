package hc

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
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
		return o.blocked(ctx, l.root, !l.snapshot)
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

// blocked opens a dialog, or takes the next one of a terminal that stays blocked; fresh says claude reported it just
// now, so its msg is newer than the screen (HC-10, HC-11, HC-26).
func (o *observer) blocked(ctx context.Context, rec record, fresh bool) error {
	key := rec.Kind + "\x00" + rec.Msg
	if o.phase == phaseBlocked && key == o.blockKey {
		return nil
	}
	text, err := o.read(ctx)
	if err != nil {
		return err
	}
	if o.move(ctx, phaseBlocked) {
		o.dialog = runtime.DialogCheck{}
	}
	o.blockKey, o.block = key, rec
	return o.page(ctx, text, fresh)
}

// look reads a dialog that still blocks the terminal, once fanin's last input had time to show (HC-26, AW-71).
func (o *observer) look(ctx context.Context) error {
	text, err := o.read(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" || o.r.promptedSince(o.h, o.r.clock.Now().Add(-runtime.DialogSettle)) {
		return nil
	}
	return o.page(ctx, text, false)
}

// page reports the dialog page in text, or submits a last page whose questions all have their answer.
func (o *observer) page(ctx context.Context, text string, fresh bool) error {
	key, p, ev := o.asked(text, fresh)
	ev, submit := o.dialog.Look(key, p.Final, ev)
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

// asked is the open dialog's page, its key and its event: claude's msg names the first question with its full labels,
// the screen every later page and the options of a permission.
func (o *observer) asked(text string, fresh bool) (string, screen.Page, runtime.RunEvent) {
	p := screen.ParsePage(text)
	ev := runtime.DialogEvent(p)
	msg := strings.TrimSpace(o.block.Msg)
	if o.block.Kind != BlockQuestion {
		p.Final = false
		if len(ev.Options) == 0 {
			ev.Dialog = runtime.DialogUnreadable
			return o.blockKey + screen.UnreadableKey, p, ev
		}
		if msg != "" {
			ev.Dialog = limit(o.block.Msg)
		}
		return o.blockKey, p, ev
	}
	if inMsg := p.AskedIn(o.block.Msg); (inMsg && p.Multi) || (!inMsg && !fresh) || msg == "" {
		return p.Key, p, ev
	}
	p.Final = false
	ev.Dialog, ev.Options = limit(o.block.Msg), questionOptions(o.block.Msg)
	if len(ev.Options) == 0 && p.Answerable() && p.AskedIn(o.block.Msg) {
		ev.Options = p.Options
	}
	return o.blockKey, p, ev
}

func limit(s string) string {
	if r := []rune(s); len(r) > screen.DialogLimit {
		return string(r[:screen.DialogLimit])
	}
	return s
}

// otherWord matches the free-text row the worker names in its question.
var otherWord = regexp.MustCompile(`\bOther\b`)

// questionOptions are the labels of the trailing "(Red · Green)" group of a question, or after its last question
// mark when there is no balanced one; a label may hold parentheses itself. A question that names "Other" gets
// claude's auto-added free-text row last.
func questionOptions(msg string) []string {
	msg = strings.TrimSpace(msg)
	head, rest := "", ""
	if i := groupStart(msg); i >= 0 {
		head, rest = msg[:i-1], msg[i+1:len(msg)-1]
	} else if i := strings.LastIndex(msg, "?"); i >= 0 {
		head, rest = msg[:i+1], strings.Trim(msg[i+1:], " ()")
	}
	if strings.TrimSpace(rest) == "" {
		return nil
	}
	opts := strings.Split(rest, optionSep)
	if otherWord.MatchString(head) {
		opts = append(opts, model.FreeTextLabels[0])
	}
	return opts
}

// groupStart is the index of the "(" that the final ")" of msg closes, -1 when there is none after a space.
func groupStart(msg string) int {
	if !strings.HasSuffix(msg, ")") {
		return -1
	}
	depth := 0
	for i := len(msg) - 1; i >= 0; i-- {
		switch msg[i] {
		case ')':
			depth++
		case '(':
			depth--
		}
		if depth == 0 {
			if i > 0 && msg[i-1] == ' ' {
				return i
			}
			return -1
		}
	}
	return -1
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
	sent := o.r.lastSent(o.h)
	if !screen.Unsent(text, sent) {
		if o.enters > 0 && now.Sub(o.entered) < o.r.cfg.SubmitGrace {
			o.resume = true
			return true, nil
		}
		o.pending = false
		return false, nil
	}
	if !screen.Collapsed(text, sent) {
		o.resume = false
		o.pasteBroken(ctx, text)
		return true, nil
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

// pasteBroken reports fanin's text only partly in the box once, without an Enter or a second paste (AW-63).
func (o *observer) pasteBroken(ctx context.Context, text string) {
	if o.stuck {
		return
	}
	o.stuck = true
	o.move(ctx, phaseIdle)
	o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallPasteBroken,
		LastWords: screen.LastWords(text), Tail: text})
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

// tick runs the heartbeat checks: an open dialog, the quiet stall, the footer recheck and fanin's unconfirmed input
// (HC-12, HC-13, HC-26, AW-8).
func (o *observer) tick(ctx context.Context) error {
	quiet := time.Duration(o.r.cfg.StallSlices) * o.r.cfg.StallSlice
	switch {
	case o.phase == phaseBlocked:
		return o.look(ctx)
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
	return o.acked(ctx)
}

// acked re-sends fanin's last paste once when the worker sent no beat after it for AckWait, and reports a re-send
// that went the same way as one unacknowledged stall; nothing happens while fanin's text is in the box or a dialog
// shows (AW-62).
func (o *observer) acked(ctx context.Context) error {
	if o.pending || o.phase == phaseBlocked {
		return nil
	}
	resend := func(ctx context.Context) error { return o.r.Prompt(ctx, o.h, o.r.lastSent(o.h)) }
	beats := time.Time{}.Add(o.span(0))
	if !o.ack.Look(ctx, o.h, beats, func() (int, time.Time) { return o.r.pasted(o.h) }, resend, o.r.logger) {
		return nil
	}
	text, err := o.read(ctx)
	if err != nil {
		return err
	}
	o.emit(ctx, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallUnacked,
		LastWords: screen.LastWords(text), Tail: text})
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
