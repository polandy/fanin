package hc_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	navHint    = "\n\n  ↑/↓ to navigate · ←/→ to switch · enter to select · esc to cancel\n"
	colourPage = border + "\n  Ask  Colour   Size   Submit\n\n  Which colour do you prefer?\n\n  ❯ 1. Red\n       Red\n" +
		"    2. Green\n       Green\n    3. Blue\n       Blue\n    4. Type something else" + navHint
	singlePage = border + "\n  Ask · Colour\n\n  Which colour do you prefer?\n\n  ❯ 1. Red\n       Red\n    2. Green\n" +
		"       Green\n    3. Blue\n       Blue\n    4. Type something else" + navHint
	sizePage = border + "\n  Ask  Colour ✔   Size   Submit\n\n  Which size (in cm) fits?\n\n  ❯ 1. Small\n       Small\n" +
		"    2. Large\n       Large\n    3. Type something else" + navHint
	toppingsPage = border + "\n  Ask  Colour ✔   Toppings   Submit\n\n  Which toppings go on?\n\n  ❯ 1. [ ] Cheese\n" +
		"           Cheese\n    2. [ ] Ham\n           Ham\n    3. [ ] Type something else\n       Next" + navHint
	submitPage = border + "\n  Ask  Colour ✔   Size ✔   Submit\n\n  Colour:  Green\n  Size:    Small\n\n" +
		"  ❯ 1. Submit answers\n    2. Cancel" + navHint
)

func keyArgv(key string) []string { return hcv("keys", "--json", addr, key) }

func (f *fixture) shows(text string) {
	f.runner.Expect(readArgv(hc.ScreenLines), testutil.Reply{Stdout: text})
}

// press expects key and presses it as an owner answer.
func (f *fixture) press(t *testing.T, key string) {
	t.Helper()
	f.runner.Expect(keyArgv(key), testutil.Reply{Stdout: enterWorking})
	if err := f.rt.Press(t.Context(), want, key); err != nil {
		t.Fatalf("Press: %v", err)
	}
}

// dialogOpen starts an observation of a terminal whose dialog question just opened with the screen text.
func dialogOpen(t *testing.T, f *fixture, text string) *watch {
	t.Helper()
	f.shows(text)
	w := f.observe(t)
	w.send(snapshot(w.next(), "live", workingRun))
	w.expect(t, runtime.RunEventWorking)
	w.send(statusLine(w.next(), blockedRoot("question", question), noRecords))
	return w
}

// looked is the dialog event of the next heartbeat, whose screen read shows text.
func (w *watch) looked(t *testing.T, text string) runtime.RunEvent {
	t.Helper()
	w.f.shows(text)
	w.pass(t, beat)
	return w.expect(t, runtime.RunEventDialog)[0]
}

// handled returns once the observer is done with every line before it: the stream takes one line at a time.
func (w *watch) handled() { w.send(eventLine(w.next(), "title", `{}`)) }

func TestDialogPages(t *testing.T) {
	t.Run("HC-26_two_questions_are_asked_in_turn_and_submitted_once", func(t *testing.T) {
		f := newFixture(t)
		w := dialogOpen(t, f, colourPage)
		if ev := w.expect(t, runtime.RunEventDialog)[0]; ev.Dialog != question || ev.Repeat {
			t.Errorf("first dialog = %+v, want the msg", ev)
		}
		f.press(t, "2")
		ev := w.looked(t, sizePage)
		if !strings.HasPrefix(ev.Dialog, "Which size (in cm) fits?") || ev.Repeat {
			t.Errorf("second dialog = %+v, want the new size question", ev)
		}
		if diff := cmp.Diff([]string{"Small", "Large", "Type something else"}, ev.Options); diff != "" {
			t.Errorf("options (-want +got):\n%s", diff)
		}
		f.press(t, "1")
		f.shows(submitPage)
		f.runner.Expect(keyArgv(runtime.KeySubmit), testutil.Reply{Stdout: enterWorking})
		w.pass(t, beat)
		w.status("working")
		w.expect(t, runtime.RunEventWorking)
		f.runner.Done()
	})
	t.Run("HC-26_a_submit_that_did_not_take_is_asked_and_not_pressed_again", func(t *testing.T) {
		f := newFixture(t)
		w := dialogOpen(t, f, colourPage)
		w.expect(t, runtime.RunEventDialog)
		f.press(t, "2")
		f.shows(submitPage)
		f.runner.Expect(keyArgv(runtime.KeySubmit), testutil.Reply{Stdout: enterWorking})
		w.pass(t, beat)
		w.handled()
		for range 2 {
			if ev := w.looked(t, submitPage); !ev.Repeat || !cmp.Equal(ev.Options, []string{"Submit answers", "Cancel"}) {
				t.Errorf("dialog = %+v, want the submit page as a repeat", ev)
			}
		}
		f.runner.Done()
		if n := countCalls(f, keyArgv(runtime.KeySubmit)); n != 1 {
			t.Errorf("submits = %d, want 1", n)
		}
	})
	t.Run("HC-26_a_refused_submit_and_a_failed_look_are_unreachable", func(t *testing.T) {
		f := newFixture(t)
		w := dialogOpen(t, f, colourPage)
		w.expect(t, runtime.RunEventDialog)
		f.press(t, "2")
		f.shows(submitPage)
		f.runner.Expect(keyArgv(runtime.KeySubmit), hcErr("finished", 11))
		w.pass(t, beat)
		if ev := w.expect(t, runtime.RunEventUnreachable)[0]; !errors.Is(ev.Err, runtime.ErrPromptRefused) {
			t.Errorf("err = %v, want ErrPromptRefused", ev.Err)
		}
		w.closed(t)

		f = newFixture(t)
		w = dialogOpen(t, f, colourPage)
		w.expect(t, runtime.RunEventDialog)
		for range cfg.ReadRetries + 1 {
			f.runner.Expect(readArgv(hc.ScreenLines), hcErr("unavailable", 1))
		}
		w.pass(t, beat)
		for range cfg.ReadRetries {
			f.waitAndPass(t, cfg.ReadRetryInterval)
		}
		if ev := w.expect(t, runtime.RunEventUnreachable)[0]; !errors.Is(ev.Err, runtime.ErrUnreachable) {
			t.Errorf("err = %v, want ErrUnreachable", ev.Err)
		}
		w.closed(t)
	})
	t.Run("HC-27_a_multi_select_and_an_unreadable_page_press_nothing", func(t *testing.T) {
		f := newFixture(t)
		w := dialogOpen(t, f, colourPage)
		w.expect(t, runtime.RunEventDialog)
		f.press(t, "2")
		if ev := w.looked(t, toppingsPage); len(ev.Options) != 0 || ev.Repeat || !strings.Contains(ev.Screen, "[ ] Cheese") {
			t.Errorf("multi-select = %+v, want no options and the screen", ev)
		}
		f.shows("Review\n  something new")
		w.pass(t, beat)
		w.handled()
		if ev := w.looked(t, "Review\n  something new"); len(ev.Options) != 0 || ev.Repeat ||
			ev.Dialog != runtime.DialogUnreadable || !strings.Contains(ev.Screen, "something new") {
			t.Errorf("unreadable page = %+v, want no options and the screen", ev)
		}
		f.runner.Done()
		if n := countCalls(f, keyArgv(runtime.KeySubmit)); n != 0 {
			t.Errorf("keys pressed by fanin = %d, want none", n)
		}
	})
	t.Run("HC-27_a_lone_multi_select_is_not_offered_by_number", func(t *testing.T) {
		f := newFixture(t)
		page := strings.NewReplacer("Ask  Colour ✔   Toppings   Submit", "Ask · Colour", "Next", "Submit").Replace(toppingsPage)
		w := dialogOpen(t, f, page)
		if ev := w.expect(t, runtime.RunEventDialog)[0]; len(ev.Options) != 0 {
			t.Errorf("dialog = %+v, want no options", ev)
		}
	})
	t.Run("HC-26_after_a_restart_the_page_comes_from_the_screen", func(t *testing.T) {
		f := newFixture(t)
		f.shows(sizePage)
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", blockedRoot("question", question)))
		if ev := w.expect(t, runtime.RunEventDialog)[0]; !strings.HasPrefix(ev.Dialog, "Which size") || ev.Repeat {
			t.Errorf("dialog = %+v, want the size question the screen shows", ev)
		}
		f.runner.Done()
	})
	t.Run("HC-26_after_a_restart_the_first_page_keeps_the_msg", func(t *testing.T) {
		f := newFixture(t)
		f.shows(colourPage)
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", blockedRoot("question", question)))
		if ev := w.expect(t, runtime.RunEventDialog)[0]; ev.Dialog != question {
			t.Errorf("dialog = %+v, want the msg", ev)
		}
	})
	t.Run("HC-26_a_msg_without_options_takes_them_from_the_screen", func(t *testing.T) {
		f := newFixture(t)
		f.shows(strings.Replace(colourPage, "Ask  Colour   Size   Submit", "Ask · Colour", 1))
		w := f.observe(t)
		w.send(snapshot(w.next(), "live", blockedRoot("question", "answer: Which colour do you prefer?")))
		if ev := w.expect(t, runtime.RunEventDialog)[0]; len(ev.Options) != 4 {
			t.Errorf("options = %q, want the four of the screen", ev.Options)
		}
	})
	t.Run("AW-71_an_unchanged_page_is_a_repeat", func(t *testing.T) {
		f := newFixture(t)
		w := dialogOpen(t, f, colourPage)
		w.expect(t, runtime.RunEventDialog)
		if ev := w.looked(t, colourPage); !ev.Repeat || ev.Dialog != question {
			t.Errorf("dialog = %+v, want a repeat of the msg", ev)
		}
		f.runner.Done()
	})
	t.Run("HC-27_one_unreadable_look_does_not_supersede_the_question", func(t *testing.T) {
		f := newFixture(t)
		w := dialogOpen(t, f, colourPage)
		w.expect(t, runtime.RunEventDialog)
		f.shows("repainting")
		w.pass(t, beat)
		w.handled()
		if ev := w.looked(t, colourPage); !ev.Repeat || ev.Dialog != question {
			t.Errorf("dialog = %+v, want a repeat of the msg", ev)
		}
		f.runner.Done()
	})
	t.Run("AW-71_a_page_is_not_judged_while_an_input_settles_or_lands", func(t *testing.T) {
		f := newFixture(t)
		w := dialogOpen(t, f, colourPage)
		w.expect(t, runtime.RunEventDialog)
		f.press(t, "2")
		f.shows(colourPage)
		f.clock.Advance(runtime.DialogSettle)
		w.send(heartbeat(w.seq))
		w.handled()
		f.shows("")
		w.pass(t, beat)
		w.handled()
		if ev := w.looked(t, sizePage); ev.Repeat {
			t.Errorf("dialog = %+v, want the new page", ev)
		}
		f.runner.Done()
	})
	t.Run("WA-3_a_later_page_answered_in_the_pane", func(t *testing.T) {
		f := newFixture(t)
		w := dialogOpen(t, f, colourPage)
		w.expect(t, runtime.RunEventDialog)
		f.press(t, "2")
		w.looked(t, sizePage)
		f.shows(submitPage)
		f.runner.Expect(keyArgv(runtime.KeySubmit), testutil.Reply{Stdout: enterWorking})
		w.pass(t, beat)
		w.expect(t, runtime.RunEventAnsweredInPane)
		w.status("working")
		w.expect(t, runtime.RunEventWorking)
		f.runner.Done()
	})
}
