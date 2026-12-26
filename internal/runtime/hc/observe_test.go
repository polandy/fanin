package hc_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	border    = "────────────────────────────────────────"
	footer    = "  ⏵⏵ auto mode on (shift+tab to cycle)"
	reply     = "⏺ Done: PR #12 is open, CI runs."
	approval  = "⏺ Bash(rm -rf build)\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No, and tell Claude what to do differently (esc)"
	question  = "answer: Which colour do you prefer? (Red · Green · Blue)"
	permitMsg = "approve Bash: rm -rf build"
	beat      = 15 * time.Second
)

func screen(body, input, foot string) string {
	return body + "\n\n" + border + "\n❯ " + input + "\n" + border + "\n" + foot + "\n"
}

var idleScreen = screen(reply, "", footer)

// leftPaste is claude's placeholder for a paste left in the input box.
const leftPaste = "[Pasted text #1 +3 lines]"

// watch is one Observe under test.
type watch struct {
	f        *fixture
	s        *stream
	ch       <-chan runtime.RunEvent
	seq      int
	deadline time.Time
}

// observe starts Observe on the handle want and takes its stream open and its first liveness wait.
func (f *fixture) observe(t *testing.T) *watch {
	t.Helper()
	ch, err := f.rt.Observe(t.Context(), want)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	w := &watch{f: f, ch: ch}
	w.reopen(t)
	return w
}

// reopen takes a stream open and the liveness wait after it.
func (w *watch) reopen(t *testing.T) {
	t.Helper()
	w.s = w.f.open(t)
	w.arm(t, cfg.HeartbeatMiss)
}

// arm takes a liveness wait of d.
func (w *watch) arm(t *testing.T, d time.Duration) {
	t.Helper()
	w.f.wait(t, d)
	w.deadline = w.f.clock.Now().Add(d)
}

func (w *watch) send(line string) { w.s.lines <- line }

func (w *watch) next() int { w.seq++; return w.seq }

func (w *watch) status(state string) { w.send(statusLine(w.next(), root(state), noRecords)) }

// pass lets d go by in heartbeat steps, taking each liveness re-arm; nothing may be emitted meanwhile.
func (w *watch) pass(t *testing.T, d time.Duration) {
	t.Helper()
	for range int(d / beat) {
		w.f.clock.Advance(beat)
		if !w.f.clock.Now().Before(w.deadline) {
			got := <-w.f.clock.waits
			w.deadline = w.f.clock.Now().Add(got)
		}
		w.send(heartbeat(w.seq))
	}
}

func (w *watch) event(t *testing.T) runtime.RunEvent {
	t.Helper()
	ev, ok := <-w.ch
	if !ok {
		t.Fatal("events closed, want one more")
	}
	return ev
}

func (w *watch) expect(t *testing.T, types ...runtime.RunEventType) []runtime.RunEvent {
	t.Helper()
	var evs []runtime.RunEvent
	var got []runtime.RunEventType
	for range types {
		ev := w.event(t)
		evs, got = append(evs, ev), append(got, ev.Type)
	}
	if diff := cmp.Diff(types, got); diff != "" {
		t.Fatalf("events (-want +got):\n%s", diff)
	}
	return evs
}

func (w *watch) closed(t *testing.T) {
	t.Helper()
	if ev, ok := <-w.ch; ok {
		t.Fatalf("event %+v, want the channel closed", ev)
	}
}

func TestObserveStatus(t *testing.T) {
	t.Run("HC-9_working_blocked_done_and_repeats", func(t *testing.T) {
		f := newFixture(t)
		f.shows(singlePage)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		f.runner.Expect(sendArgv, testutil.Reply{Stdout: sentReply})
		f.runner.Expect(readArgv(hc.InputLines), idleRead())
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", workingRun))
		w.expect(t, runtime.RunEventWorking)
		w.status("working")
		w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
		ev := w.expect(t, runtime.RunEventDialog)[0]
		if ev.Status != "blocked" || !ev.At.Equal(start) {
			t.Errorf("dialog event = %+v, want status blocked at %s", ev, start)
		}
		w.status("working")
		w.expect(t, runtime.RunEventAnsweredInPane, runtime.RunEventWorking)
		w.status("done")
		ev = w.expect(t, runtime.RunEventIdle)[0]
		if ev.LastWords != reply || ev.Tail != idleScreen || ev.Status != "done" || ev.BGFooter {
			t.Errorf("idle = %+v, want last words %q and the screen", ev, reply)
		}
		w.status("done")
		if err := f.rt.Prompt(t.Context(), want, prompt); err != nil {
			t.Fatal(err)
		}
		w.status("working")
		w.expect(t, runtime.RunEventWorking)
		f.runner.Done()
	})
	t.Run("HC-9_done_with_a_child_record_waits_for_the_subagent", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", workingRun))
		w.expect(t, runtime.RunEventWorking)
		w.send(statusLine(w.next(), root("done"), oneRecord))
		w.send(statusLine(w.next(), root("done"), noRecords))
		w.expect(t, runtime.RunEventIdle)
		f.runner.Done()
	})
	t.Run("GH-64_idle_with_the_usage_limit_notice_carries_it", func(t *testing.T) {
		f := newFixture(t)
		limited := screen("⏺ Usage limit reached ∙ resets 3pm", "", footer)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: limited})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("done")))
		if ev := w.expect(t, runtime.RunEventIdle)[0]; ev.Quota != "⏺ Usage limit reached ∙ resets 3pm" {
			t.Errorf("idle = %+v, want the notice in Quota", ev)
		}
		f.runner.Done()
	})
	t.Run("HC-9_error_is_idle_with_status_error", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("error")))
		if ev := w.expect(t, runtime.RunEventIdle)[0]; ev.Status != "error" || ev.Tail != idleScreen {
			t.Errorf("idle = %+v, want status error with the screen", ev)
		}
		f.runner.Done()
	})
	t.Run("HC-9_unknown_status_word_is_unreachable", func(t *testing.T) {
		f := newFixture(t)
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", root("sleeping")))
		ev := w.expect(t, runtime.RunEventUnreachable)[0]
		if !errors.Is(ev.Err, runtime.ErrOddAnswer) {
			t.Errorf("err = %v, want ErrOddAnswer", ev.Err)
		}
		w.closed(t)
	})
	t.Run("HC-9_unreadable_line_is_unreachable", func(t *testing.T) {
		f := newFixture(t)
		w := f.observe(t)
		w.send("not json")
		if ev := w.expect(t, runtime.RunEventUnreachable)[0]; !errors.Is(ev.Err, runtime.ErrOddAnswer) {
			t.Errorf("err = %v, want ErrOddAnswer", ev.Err)
		}
		w.closed(t)
	})
}

func TestQuestionOptionsRelayed(t *testing.T) {
	cases := []struct {
		name, msg string
		want      []string
	}{
		{"HC-10_observed_other_sentence", "answer: Which folder does the scope gate allow? Pick one, or type the exact path under Other. (eslint-rules/ · build/ · scripts/lint-rules/)",
			[]string{"eslint-rules/", "build/", "scripts/lint-rules/", "Type something."}},
		{"HC-10_plain_options", "answer: Colour? (Red · Green · Blue)", []string{"Red", "Green", "Blue"}},
		{"HC-10_extra_sentence_no_other", "answer: Ship it? Pick one. (Go · Stop)", []string{"Go", "Stop"}},
		{"HC-10_no_paren_after_question_mark", "answer: Ship it? Go · Stop", []string{"Go", "Stop"}},
		{"HC-10_unparsable_has_no_options", "answer: just some words", nil},
		{"HC-10_empty_group", "answer: Ship it? ()", nil},
		{"HC-10_recommended_on_the_first_option", "answer: Date? (Published, 2026-12-21 (Recommended) · Other values or date)",
			[]string{"Published, 2026-12-21 (Recommended)", "Other values or date"}},
		{"HC-10_recommended_on_a_middle_option", "answer: Colour? (Red · Green (Recommended) · Blue)",
			[]string{"Red", "Green (Recommended)", "Blue"}},
		{"HC-10_recommended_on_the_last_option", "answer: Colour? (Red · Green · Blue (Recommended))",
			[]string{"Red", "Green", "Blue (Recommended)"}},
		{"HC-10_two_labels_with_parentheses", "answer: Colour? (Red (warm) · Blue (cold (icy)))",
			[]string{"Red (warm)", "Blue (cold (icy))"}},
		{"HC-10_parentheses_in_the_question", "answer: Ship v2 (beta) now (today)? (Go (Recommended) · Stop)",
			[]string{"Go (Recommended)", "Stop"}},
		{"HC-10_unbalanced_falls_back_to_the_question_mark", "answer: Ship it? Go) · Stop)", []string{"Go)", "Stop"}},
		{"HC-10_unbalanced_without_question_mark", "answer: Ship it Go · Stop)", nil},
		{"HC-10_group_without_a_space_before_it", "answer: call f(x)", nil},
		{"HC-10_no_group", "answer: Ship it?", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.shows(idleScreen)
			w := f.observe(t)
			w.send(snapshot(w.next(), "live", workingRun))
			w.expect(t, runtime.RunEventWorking)
			w.send(statusLine(w.next(), blockedRoot("question", c.msg), noRecords))
			ev := w.expect(t, runtime.RunEventDialog)[0]
			if ev.Dialog != c.msg || !cmp.Equal(ev.Options, c.want) {
				t.Errorf("dialog = %q %q, want the full msg and %q", ev.Dialog, ev.Options, c.want)
			}
		})
	}
}

func TestObserveDialogs(t *testing.T) {
	t.Run("HC-10_question_takes_msg_before_the_screen", func(t *testing.T) {
		f := newFixture(t)
		f.shows(singlePage)
		f.shows(singlePage)
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", blockedRoot("question", question)))
		ev := w.expect(t, runtime.RunEventDialog)[0]
		if ev.Dialog != question || !cmp.Equal(ev.Options, []string{"Red", "Green", "Blue"}) {
			t.Errorf("dialog = %q %q, want the msg and its three options", ev.Dialog, ev.Options)
		}
		w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
		w.send(statusLine(w.next(), blockedRoot("question", "answer: Ship it? (Yes · No)"), noRecords))
		if ev := w.expect(t, runtime.RunEventDialog)[0]; !cmp.Equal(ev.Options, []string{"Yes", "No"}) {
			t.Errorf("second dialog options = %q", ev.Options)
		}
		f.runner.Done()
	})
	t.Run("HC-11_permission_takes_options_from_the_screen", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: screen(approval, "", footer)})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", blockedRoot("permission", permitMsg)))
		ev := w.expect(t, runtime.RunEventDialog)[0]
		if ev.Dialog != permitMsg || !cmp.Equal(ev.Options, []string{"Yes", "No, and tell Claude what to do differently (esc)"}) {
			t.Errorf("dialog = %q %q", ev.Dialog, ev.Options)
		}
		f.runner.Done()
	})
	t.Run("HC-11_permission_without_options_is_unreadable", func(t *testing.T) {
		f := newFixture(t)
		f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: idleScreen})
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", blockedRoot("auth", "log in")))
		if ev := w.expect(t, runtime.RunEventDialog)[0]; ev.Dialog != runtime.DialogUnreadable || len(ev.Options) != 0 {
			t.Errorf("dialog = %q %q, want unreadable", ev.Dialog, ev.Options)
		}
		f.runner.Done()
	})
	t.Run("HC-11_failed_screen_read_is_retried_then_unreachable", func(t *testing.T) {
		f := newFixture(t)
		for range cfg.ReadRetries + 1 {
			f.runner.Expect(readArgv(hc.ScreenLines), hcErr("unavailable", 1))
		}
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", blockedRoot("permission", permitMsg)))
		for range cfg.ReadRetries {
			f.waitAndPass(t, cfg.ReadRetryInterval)
		}
		if ev := w.expect(t, runtime.RunEventUnreachable)[0]; !errors.Is(ev.Err, runtime.ErrUnreachable) {
			t.Errorf("err = %v, want ErrUnreachable", ev.Err)
		}
		w.closed(t)
		f.runner.Done()
	})
}
