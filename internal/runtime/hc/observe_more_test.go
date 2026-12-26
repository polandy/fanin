package hc_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var (
	shellScreen = screen("⏺ started the build in the background", "", footer+" · 1 shell")
	quietWindow = cfg.StallSlice * 3
)

func TestObserveStalls(t *testing.T) {
	t.Run("HC-12_title_lines_hold_off_the_quiet_stall_heartbeats_do_not", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", workingRun))
		w.expect(t, runtime.RunEventWorking)
		w.pass(t, quietWindow-beat)
		w.send(eventLine(w.next(), "title", `{"title":"Reading a.txt"}`))
		w.pass(t, quietWindow-beat)
		w.send(eventLine(w.next(), "turn", `{"state":"working","turn":2}`))
		w.pass(t, quietWindow)
		ev := w.expect(t, runtime.RunEventStalled)[0]
		if ev.Reason != runtime.StallQuiet || ev.LastWords != reply || ev.Status != "working" {
			t.Errorf("stalled = %+v, want quiet with last words", ev)
		}
		f.runner.Done()
	})
}

func TestObserveBackground(t *testing.T) {
	small := cfg
	small.MaxBGWaits = 2
	t.Run("HC-13_live_shell_footer_holds_idle_then_carries_BGFooter", func(t *testing.T) {
		f := newFixtureWith(t, small)
		for range small.MaxBGWaits + 1 {
			f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: shellScreen})
		}
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", workingRun))
		w.expect(t, runtime.RunEventWorking)
		w.status("done")
		w.pass(t, small.StallSlice*time.Duration(small.MaxBGWaits))
		ev := w.expect(t, runtime.RunEventIdle)[0]
		if !ev.BGFooter {
			t.Errorf("idle = %+v, want BGFooter", ev)
		}
		t.Run("HC-14_self_started_turn_after_BGFooter_is_working", func(t *testing.T) {
			w.status("working")
			w.expect(t, runtime.RunEventWorking)
		})
		f.runner.Done()
	})
	t.Run("HC-13_footer_gone_is_a_plain_idle", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: shellScreen})
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.pass(t, cfg.StallSlice)
		if ev := w.expect(t, runtime.RunEventIdle)[0]; ev.BGFooter {
			t.Errorf("idle = %+v, want no BGFooter", ev)
		}
		f.runner.Done()
	})
	t.Run("AW-5_unchanged_shell_screen_is_a_bg_shell_stall", func(t *testing.T) {
		f := newFixture(t)
		slices := int(cfg.BGShellWindow / cfg.StallSlice)
		for range slices + 1 {
			f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: shellScreen})
		}
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.pass(t, cfg.BGShellWindow)
		if ev := w.expect(t, runtime.RunEventStalled)[0]; ev.Reason != runtime.StallBGShell {
			t.Errorf("stalled = %+v, want bg-shell", ev)
		}
		f.runner.Done()
	})
	t.Run("AW-8_unsent_input_gets_enter_within_the_grace", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: screen(reply, leftPaste, footer)})
		f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterWorking})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("idle")))
		w.status("working")
		w.expect(t, runtime.RunEventWorking)
		f.runner.Done()
	})
	t.Run("AW-8_unsent_input_after_the_grace_gets_enter_and_the_run_goes_on", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: sentReply})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: screen(reply, prompt, footer)})
		f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterWorking})
		w := f.observe(t)
		w.pass(t, cfg.SubmitGrace+beat)
		w.send(snapshot(w.next(), "live", root("done")))
		w.expect(t, runtime.RunEventIdle)
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		w.pass(t, beat)
		w.status("working")
		w.expect(t, runtime.RunEventWorking)
		f.runner.Done()
	})
	t.Run("AW-8_input_still_unsent_after_the_limit_is_one_unsent_input_stall", func(t *testing.T) {
		f := newFixture(t)
		unsent := screen(reply, leftPaste, footer)
		for range cfg.UnsentEnters {
			f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: unsent})
			f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterIdle})
		}
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: unsent})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.pass(t, time.Duration(cfg.UnsentEnters)*beat)
		if ev := w.expect(t, runtime.RunEventStalled)[0]; ev.Reason != runtime.StallUnsentInput || ev.LastWords != reply ||
			!ev.Unsent {
			t.Errorf("stalled = %+v, want reason %q with last words %q", ev, runtime.StallUnsentInput, reply)
		}
		w.pass(t, cfg.SubmitGrace)
		w.status("done")
		f.shows(singlePage)
		w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
		w.expect(t, runtime.RunEventDialog)
		f.runner.Done()
	})
	t.Run("AW-48_a_paste_in_a_titled_box_gets_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: titledBox(leftPaste)})
		f.runner.Expect(enterArgv, testutil.Reply{Stdout: enterWorking})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("idle")))
		w.status("working")
		w.expect(t, runtime.RunEventWorking)
		f.runner.Done()
	})
	t.Run("AW-48_a_grey_suggestion_after_a_prompt_gets_no_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: sentReply})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: titledBox("yes, write them now")})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.expect(t, runtime.RunEventIdle)
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		w.pass(t, beat)
		f.shows(singlePage)
		w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
		w.expect(t, runtime.RunEventDialog)
		f.runner.Done()
		if n := countCalls(f, enterArgv); n != 0 {
			t.Errorf("Enters = %d, want none on a suggestion", n)
		}
	})
	t.Run("AW-8_empty_input_gets_no_enter", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: sentReply})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.expect(t, runtime.RunEventIdle)
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		w.pass(t, cfg.SubmitGrace)
		f.shows(singlePage)
		w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
		w.expect(t, runtime.RunEventDialog)
		f.runner.Done()
	})
}

func TestObserveLiveness(t *testing.T) {
	t.Run("HC-15_silent_stream_is_reopened_and_a_missed_change_yields_once", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", workingRun))
		w.expect(t, runtime.RunEventWorking)
		f.clock.Advance(cfg.HeartbeatMiss)
		f.waitAndPass(t, cfg.ReadRetryInterval)
		w.reopen(t)
		w.send(snapshot(w.next(), "live", root("done")))
		w.expect(t, runtime.RunEventIdle)
		w.status("done")
		f.shows(singlePage)
		w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
		w.expect(t, runtime.RunEventDialog)
		f.runner.Done()
	})
	for name, end := range map[string]func(w *watch){
		"HC-15_ended_stream_is_reopened": func(w *watch) { close(w.s.lines) },
		"HC-15_core_restart_reopens":     func(w *watch) { w.send(eventLine(w.next(), "restarted", `{}`)) },
		"HC-15_lost_reopens":             func(w *watch) { w.send(eventLine(w.next(), "lost", `{}`)) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			w := f.observe(t)
			w.send(snapshot(w.next(), "live", workingRun))
			w.expect(t, runtime.RunEventWorking)
			end(w)
			f.waitAndPass(t, cfg.ReadRetryInterval)
			w.reopen(t)
			w.send(snapshot(w.next(), "live", workingRun))
			f.shows(singlePage)
			w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
			w.expect(t, runtime.RunEventDialog)
		})
	}
	t.Run("HC-15_missed_lines_up_to_the_fresh_snapshot_are_dropped", func(t *testing.T) {
		f := newFixture(t)
		w := f.observe(t)
		w.send(snapshot(1, "live", workingRun))
		w.expect(t, runtime.RunEventWorking)
		w.send(`{"jsonrpc":"2.0","method":"missed","params":{"seq":40}}`)
		w.send(snapshot(50, "live", workingRun))
		w.send(statusLine(45, blockedRoot("question", "old?"), noRecords))
		f.shows(singlePage)
		w.send(statusLine(51, blockedRoot("question", question), noRecords))
		if ev := w.expect(t, runtime.RunEventDialog)[0]; ev.Dialog != question {
			t.Errorf("dialog = %q, want the one after the snapshot", ev.Dialog)
		}
	})
	t.Run("HC-15_unreachable_after_the_retries", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(hcv("get", "--json", addr), hcErr("unavailable", 1))
		w := f.observe(t)
		close(w.s.lines)
		for range cfg.ReadRetries {
			f.waitAndPass(t, cfg.ReadRetryInterval)
			f.refuse(errors.New("hc: connection refused"))
		}
		ev := w.expect(t, runtime.RunEventUnreachable)[0]
		if !errors.Is(ev.Err, runtime.ErrUnreachable) {
			t.Errorf("err = %v, want ErrUnreachable", ev.Err)
		}
		mustContain(t, ev.Err, "connection refused", addr)
		w.closed(t)
		f.runner.Done()
	})
	t.Run("HC-15_not_found_after_the_retries_is_gone", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(hcv("get", "--json", addr), hcErr("not_found", 3))
		w := f.observe(t)
		close(w.s.lines)
		for range cfg.ReadRetries {
			f.waitAndPass(t, cfg.ReadRetryInterval)
			f.refuse(errors.New("hc: no such terminal"))
		}
		w.expect(t, runtime.RunEventGone)
		w.closed(t)
		f.runner.Done()
	})
}

func TestObserveGone(t *testing.T) {
	for name, line := range map[string]func(w *watch) string{
		"HC-16_finished_event": func(w *watch) string { return eventLine(w.next(), "finished", `{"exit_code":0}`) },
		"HC-16_removed_event":  func(w *watch) string { return eventLine(w.next(), "removed", `{}`) },
		"HC-16_finished_snapshot": func(w *watch) string {
			return snapshot(w.next(), "finished", root("done"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			w := f.observe(t)
			w.send(line(w))
			w.expect(t, runtime.RunEventGone)
			w.closed(t)
		})
	}
	t.Run("HC-16_recorded_fixture_replays", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		w := f.observe(t)
		lines := fixtureLines(t)
		send := func(from, to int) {
			for _, l := range lines[from:to] {
				w.send(l)
			}
		}
		send(0, 1)
		w.expect(t, runtime.RunEventWorking)
		send(1, 7)
		w.expect(t, runtime.RunEventIdle)
		send(7, 8)
		w.expect(t, runtime.RunEventAnsweredInPane, runtime.RunEventWorking)
		send(8, 10)
		w.expect(t, runtime.RunEventIdle)
		send(10, len(lines))
		f.runner.Done()
	})
}

// fixtureLines is the recorded hc 0.1.22 stream, moved to terminal addr.
func fixtureLines(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/events-0.1.22.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(strings.TrimSpace(string(b)), `"t1"`, `"`+addr+`"`)
	return strings.Split(text, "\n")
}
