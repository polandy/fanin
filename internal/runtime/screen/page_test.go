package screen

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	rule    = "────────────────────────────────────────"
	navHint = "  ↑/↓ to navigate · ←/→ to switch · enter to select · esc to cancel"
	// sizePage, toppingsPage and submitScreen are pages of claude 2.1.354 as its terminal shows them.
	sizePage = "❯ do it\n\n" + rule + "\n  Ask  Colour ✔   Size   Submit\n\n  Which size (in cm) fits?\n\n" +
		"  ❯ 1. Small\n       Small\n    2. Large (Recommended)\n       Large\n    3. Type something else\n\n" + navHint
	toppingsPage = rule + "\n  Ask  Colour ✔   Toppings   Submit\n\n  Which toppings go on?\n\n  ❯ 1. [ ] Cheese\n" +
		"           Cheese\n    2. [✔] Ham\n           Ham\n    3. [ ] Type something else\n       Next\n\n" + navHint
	submitScreen = rule + "\n  Ask  Colour ✔   Size ✔   Submit\n\n  Colour:  Green (Recommended)\n  Size:    Small\n\n" +
		"  ❯ 1. Submit answers\n    2. Cancel\n\n" + navHint
)

func TestParsePage(t *testing.T) {
	t.Run("HC-26_a_later_question_has_its_own_options", func(t *testing.T) {
		p := ParsePage(sizePage)
		if p.Question != "Which size (in cm) fits?" || !p.Answerable() || p.Final || p.Single {
			t.Errorf("page = %+v, want the answerable size question", p)
		}
		if diff := cmp.Diff([]string{"Small", "Large (Recommended)", "Type something else"}, p.Options); diff != "" {
			t.Errorf("options (-want +got):\n%s", diff)
		}
		if !strings.HasPrefix(p.Shown, "  Ask  Colour ✔") || strings.Contains(p.Shown, "do it") {
			t.Errorf("shown = %q, want the page from its tab bar on", p.Shown)
		}
	})
	t.Run("HC-26_a_picked_option_keeps_the_key", func(t *testing.T) {
		if a, b := ParsePage(sizePage).Key, ParsePage(strings.Replace(sizePage, "1. Small", "1. Small ✔", 1)).Key; a != b {
			t.Errorf("keys %q and %q, want one key", a, b)
		}
		if a, b := ParsePage(toppingsPage).Key, ParsePage(strings.Replace(toppingsPage, "[ ] Cheese", "[✔] Cheese", 1)).Key; a != b {
			t.Errorf("keys %q and %q, want one key", a, b)
		}
	})
	t.Run("HC-27_checkboxes_are_not_answerable", func(t *testing.T) {
		if p := ParsePage(toppingsPage); !p.Multi || p.Answerable() || p.Final {
			t.Errorf("page = %+v, want a multi-select page", p)
		}
	})
	for _, c := range []struct {
		name, text string
		final      bool
	}{
		{"HC-26_all_answered_is_final", submitScreen, true},
		{"HC-27_an_open_question_is_not_final", strings.Replace(submitScreen, "Size ✔", "Size", 1), false},
		{"HC-27_no_tab_bar_is_not_final", strings.Replace(submitScreen, "  Ask  Colour ✔   Size ✔   Submit\n", "", 1), false},
		{"HC-27_other_options_are_not_final", strings.Replace(submitScreen, "2. Cancel", "2. Discard", 1), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if p := ParsePage(c.text); p.Final != c.final || !p.Answerable() {
				t.Errorf("page = %+v, want final %v and answerable", p, c.final)
			}
		})
	}
	t.Run("HC-27_no_options_is_unreadable_and_shows_the_screen", func(t *testing.T) {
		p := ParsePage("Pick a plan\n\n  free text only " + strings.Repeat("x", 2*ShownLimit))
		if p.Key != UnreadableKey || p.Answerable() || !strings.HasPrefix(p.Shown, "Pick a plan\n") ||
			len([]rune(p.Shown)) != ShownLimit {
			t.Errorf("page = %+v, want unreadable with the screen cut to %d runes", p, ShownLimit)
		}
	})
	t.Run("HC-26_options_above_the_dialog_lines_are_found", func(t *testing.T) {
		long := strings.Replace(sizePage, "       Large\n", strings.Repeat("       more\n", DialogLines), 1)
		if p := ParsePage(long); len(p.Options) != 3 {
			t.Errorf("options = %q, want three", p.Options)
		}
	})
}

func TestPageAtTheWindowEdge(t *testing.T) {
	_, options, _ := strings.Cut(sizePage, "  ❯ 1.")
	below := strings.Count(options, "\n")
	for first := DialogLines - 4; first <= DialogLines+2; first++ {
		pad := strings.Repeat("       more\n", first-below-1)
		p := ParsePage(strings.Replace(sizePage, "       Large\n", "       Large\n"+pad, 1))
		if p.Question != "Which size (in cm) fits?" || len(p.Options) != 3 || !strings.Contains(p.Shown, "Ask  Colour ✔") {
			t.Errorf("HC-26 option 1 at line %d from the bottom: %+v, want the question and its tab bar", first, p)
		}
		s := ParsePage(strings.Replace(strings.Replace(sizePage, "Ask  Colour ✔   Size   Submit", "Ask · Size", 1),
			"       Large\n", "       Large\n"+pad, 1))
		if !s.Single {
			t.Errorf("HC-26 option 1 at line %d from the bottom: %+v, want a single question", first, s)
		}
	}
}

func TestAskedIn(t *testing.T) {
	single := strings.Replace(sizePage, "Ask  Colour ✔   Size   Submit", "Ask · Size", 1)
	for _, c := range []struct {
		name, text, msg string
		want            bool
	}{
		{"HC-26_the_same_question", sizePage, "answer: Which size (in cm) fits? (Small · Large (Recommended))", true},
		{"HC-26_another_question", sizePage, "answer: Which colour? (Red · Green)", false},
		{"HC-26_the_same_words_with_other_options", sizePage, "answer: Which size (in cm) fits? (S · L)", false},
		{"HC-26_a_single_question_is_always_the_msg", single, "answer: Which si…", true},
		{"HC-26_an_unreadable_page_is_none", "nothing", "answer: nothing", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ParsePage(c.text).AskedIn(c.msg); got != c.want {
				t.Errorf("AskedIn = %v, want %v", got, c.want)
			}
		})
	}
}
