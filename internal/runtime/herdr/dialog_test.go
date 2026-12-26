package herdr_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/herdr"
)

const (
	navHint    = "\n\n  ↑/↓ to navigate · ←/→ to switch · enter to select · esc to cancel\n"
	colourPage = border + "\n  Ask  Colour   Size   Submit\n\n  Which colour do you prefer?\n\n  ❯ 1. Red\n       Red\n" +
		"    2. Green\n       Green\n    3. Type something else" + navHint
	sizePage = border + "\n  Ask  Colour ✔   Size   Submit\n\n  Which size (in cm) fits?\n\n  ❯ 1. Small\n       Small\n" +
		"    2. Large\n       Large\n    3. Type something else" + navHint
	toppingsPage = border + "\n  Ask  Colour ✔   Toppings   Submit\n\n  Which toppings go on?\n\n  ❯ 1. [ ] Cheese\n" +
		"           Cheese\n    2. [ ] Ham\n           Ham\n       Next" + navHint
	submitPage = border + "\n  Ask  Colour ✔   Size ✔   Submit\n\n  Colour:  Green\n  Size:    Small\n\n" +
		"  ❯ 1. Submit answers\n    2. Cancel" + navHint
)

// answer presses key as an owner answer and turns the pane to next.
func (o *obs) answer(key, next string) {
	o.t.Helper()
	if err := o.rt.Press(o.t.Context(), want, key); err != nil {
		o.t.Fatalf("Press: %v", err)
	}
	o.fake.set(herdr.StatusBlocked, next)
}

// keys is how many keys went to the pane so far.
func (o *obs) keys() int {
	n := 0
	o.fake.do(func(p *paneFake) { n = p.enters })
	return n
}

func TestDialogPages(t *testing.T) {
	t.Run("HC-26_two_questions_are_asked_in_turn_and_submitted_once", func(t *testing.T) {
		o := observe(t, herdr.StatusBlocked, colourPage)
		o.answer("2", sizePage)
		o.tick(1)
		if ev := o.last(); ev.Repeat || !cmp.Equal(ev.Options, []string{"Small", "Large", "Type something else"}) {
			t.Errorf("second dialog = %+v, want the size question", ev)
		}
		o.answer("1", submitPage)
		o.tick(1)
		if n := o.keys(); n != 3 {
			t.Errorf("keys = %d, want two answers and one submit", n)
		}
		o.tick(1)
		if ev := o.last(); o.keys() != 3 || !ev.Repeat || !cmp.Equal(ev.Options, []string{"Submit answers", "Cancel"}) {
			t.Errorf("after the submit: %d keys, %+v; want no second submit and the page as a repeat", o.keys(), ev)
		}
		o.fake.set(herdr.StatusWorking, workingPane(1, 0))
		o.tick(1)
	})
	t.Run("HC-26_a_second_dialog_without_work_between_is_submitted_too", func(t *testing.T) {
		o := observe(t, herdr.StatusBlocked, colourPage)
		o.answer("2", submitPage)
		o.tick(1)
		o.fake.set(herdr.StatusBlocked, "repainting")
		o.tick(1)
		o.fake.set(herdr.StatusBlocked, submitPage)
		o.tick(2)
		if n := o.keys(); n != 2 {
			t.Fatalf("keys = %d, want one answer and one submit of the first dialog", n)
		}
		o.fake.set(herdr.StatusBlocked, colourPage)
		o.tick(1)
		if ev := o.last(); ev.Repeat {
			t.Errorf("dialog = %+v, want the second dialog's question as new", ev)
		}
		o.answer("1", submitPage)
		o.tick(3)
		if n := o.keys(); n != 4 {
			t.Errorf("keys = %d, want an answer and a submit per dialog", n)
		}
	})
	t.Run("HC-27_a_multi_select_and_an_unreadable_page_press_nothing", func(t *testing.T) {
		o := observe(t, herdr.StatusBlocked, colourPage)
		o.answer("2", toppingsPage)
		o.tick(1)
		if ev := o.last(); len(ev.Options) != 0 || ev.Repeat || !strings.Contains(ev.Screen, "[ ] Cheese") {
			t.Errorf("multi-select = %+v, want no options and the screen", ev)
		}
		o.fake.set(herdr.StatusBlocked, "Review\n  something new")
		n := len(o.got)
		o.tick(1)
		if len(o.got) != n {
			t.Errorf("first unreadable look = %+v, want nothing yet", o.last())
		}
		o.tick(1)
		if ev := o.last(); ev.Dialog != runtime.DialogUnreadable || ev.Repeat || !strings.Contains(ev.Screen, "something new") {
			t.Errorf("unreadable page = %+v, want the screen", ev)
		}
		if n := o.keys(); n != 1 {
			t.Errorf("keys = %d, want the owner's only", n)
		}
	})
	t.Run("AW-71_a_page_read_while_a_key_went_out_is_dropped", func(t *testing.T) {
		o := observe(t, herdr.StatusBlocked, colourPage)
		o.answer("2", sizePage)
		o.clk.Advance(poll - runtime.DialogSettle)
		if err := o.rt.Press(t.Context(), want, "1"); err != nil {
			t.Fatal(err)
		}
		o.clk.Advance(runtime.DialogSettle)
		o.settle()
		if diff := cmp.Diff(types(runtime.RunEventDialog), o.types()); diff != "" {
			t.Errorf("events (-want +got):\n%s", diff)
		}
	})
	t.Run("HC-26_WA-3_a_final_page_answered_in_the_pane_is_submitted", func(t *testing.T) {
		o := observe(t, herdr.StatusBlocked, submitPage)
		if diff := cmp.Diff(types(runtime.RunEventAnsweredInPane), o.types()); diff != "" {
			t.Errorf("events (-want +got):\n%s", diff)
		}
		if n := o.keys(); n != 1 {
			t.Errorf("keys = %d, want one submit", n)
		}
	})
}
