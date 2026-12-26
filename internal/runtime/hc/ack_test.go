package hc_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// fakeAcks is the store's newest liveness beat of the run, as the test sets it.
type fakeAcks struct {
	mu sync.Mutex
	at time.Time
	ok bool
}

func (f *fakeAcks) LastSeen(_ context.Context, _ model.RunID, _ ...model.TelemetryKind) (time.Time, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.at, f.ok, nil
}

func (f *fakeAcks) beat(at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.at, f.ok = at, true
}

// halfPrompt is the start of prompt left inline in the box: a paste claude did not collapse.
const halfPrompt = "do the"

func ackFixture(t *testing.T, acks *fakeAcks) *fixture {
	t.Helper()
	c := cfg
	c.Acks = acks
	return newFixtureWith(t, c)
}

// expectSend scripts one Prompt of prompt whose text leaves the box at once.
func (f *fixture) expectSend() {
	f.runner.Expect(readArgv(hc.InputLines), idleRead())
	f.runner.Expect(sendArgv, testutil.Reply{Stdout: sentReply})
	f.runner.Expect(readArgv(hc.InputLines), idleRead())
}

// endWithDialog sends a question and takes its event, the positive signal that nothing else was emitted before it.
func (w *watch) endWithDialog(t *testing.T) {
	t.Helper()
	w.f.shows(singlePage)
	w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
	w.expect(t, runtime.RunEventDialog)
}

func TestObserveAcknowledgement(t *testing.T) {
	wait := runtime.DefaultAckWait
	old := start.Add(-time.Hour)

	t.Run("AW-62_a_beat_after_the_send_acknowledges_the_nudge", func(t *testing.T) {
		acks := &fakeAcks{at: old, ok: true}
		f := ackFixture(t, acks)
		f.expectSend()
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		acks.beat(start.Add(time.Second))
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.expect(t, runtime.RunEventIdle)
		w.pass(t, 3*wait)
		w.endWithDialog(t)
		f.runner.Done()
		if n := countCalls(f, sendArgv); n != 1 {
			t.Errorf("sends = %d, want no re-send of an acknowledged nudge", n)
		}
	})

	t.Run("AW-62_unacknowledged_is_re_sent_once_then_twice_is_one_stall", func(t *testing.T) {
		acks := &fakeAcks{at: old, ok: true}
		f := ackFixture(t, acks)
		f.expectSend()
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		f.expectSend()
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.expect(t, runtime.RunEventIdle)
		// The first tick after the send starts the window; the re-send starts the next one.
		w.pass(t, 2*wait+beat)
		ev := w.expect(t, runtime.RunEventStalled)[0]
		if n := countCalls(f, sendArgv); n != 2 {
			t.Errorf("sends = %d, want one re-send before the stall", n)
		}
		if ev.Reason != runtime.StallUnacked || ev.LastWords != reply || ev.Unsent {
			t.Errorf("stalled = %+v, want %q with last words", ev, runtime.StallUnacked)
		}
		w.pass(t, 2*wait)
		w.endWithDialog(t)
		f.runner.Done()
	})
}

func TestObserveAckWaits(t *testing.T) {
	wait := runtime.DefaultAckWait
	old := start.Add(-time.Hour)

	t.Run("AW-62_a_run_that_never_beat_is_not_checked", func(t *testing.T) {
		f := ackFixture(t, &fakeAcks{})
		f.expectSend()
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.expect(t, runtime.RunEventIdle)
		w.pass(t, 3*wait)
		w.endWithDialog(t)
		f.runner.Done()
	})

	t.Run("AW-62_nothing_is_re_sent_into_a_dialog", func(t *testing.T) {
		f := ackFixture(t, &fakeAcks{at: old, ok: true})
		f.expectSend()
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		f.shows(singlePage)
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", blockedRoot("question", question)))
		w.expect(t, runtime.RunEventDialog)
		for range int(3 * wait / beat) {
			w.looked(t, singlePage)
		}
		w.status("working")
		w.expect(t, runtime.RunEventAnsweredInPane, runtime.RunEventWorking)
		f.runner.Done()
	})

	t.Run("AW-63_a_half_paste_gets_no_enter_and_one_paste_broken_stall", func(t *testing.T) {
		f := ackFixture(t, &fakeAcks{at: old, ok: true})
		f.expectSend()
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: screen(reply, halfPrompt, footer)})
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		ev := w.expect(t, runtime.RunEventStalled)[0]
		if ev.Reason != runtime.StallPasteBroken || ev.Unsent {
			t.Errorf("stalled = %+v, want %q without Unsent", ev, runtime.StallPasteBroken)
		}
		w.pass(t, 3*wait)
		w.endWithDialog(t)
		f.runner.Done()
		if n := countCalls(f, enterArgv); n != 0 {
			t.Errorf("Enters = %d, want none on a half paste", n)
		}
	})
}

func TestPromptPasteCheck(t *testing.T) {
	t.Run("AW-63_a_half_paste_is_ErrPasteBroken_without_an_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: idleUnstarted})
		for range hc.DefaultUnsentEnters + 1 {
			f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: titledBox(halfPrompt)})
		}
		waits, err := f.promptServed()
		if !errors.Is(err, runtime.ErrPasteBroken) || errors.Is(err, runtime.ErrNotSubmitted) {
			t.Fatalf("Prompt = %v, want ErrPasteBroken and not ErrNotSubmitted", err)
		}
		mustContain(t, err, taskID, addr)
		if len(waits) != hc.DefaultUnsentEnters {
			t.Errorf("waits = %v, want %d looks for the rest of the paste", waits, hc.DefaultUnsentEnters)
		}
		f.runner.Done()
	})

	t.Run("AW-63_a_half_paste_at_start_gets_no_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(runArgv, testutil.Reply{Stdout: runAnswer})
		for range cfg.WorkChecks {
			f.runner.Expect(readArgv(hc.InputLines), testutil.Reply{Stdout: "╭────╮\n❯ " + halfPrompt + "\n"})
		}
		f.stopScript()
		done := f.startAsync(spec)
		s := f.ready(t)
		s.lines <- snapshot(1, "live", root("idle"))
		for range cfg.WorkChecks {
			f.waitAndPass(t, cfg.WorkCheckInterval)
		}
		res := <-done
		if !errors.Is(res.err, runtime.ErrNotWorking) {
			t.Fatalf("Start = %v, want ErrNotWorking", res.err)
		}
		f.runner.Done()
		if n := countCalls(f, enterArgv); n != 0 {
			t.Errorf("Enters = %d, want none on a half paste", n)
		}
	})
}
