package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/google/go-cmp/cmp"
)

const (
	lineOne    = " one"
	lineTwo    = " two"
	titleQueue = "Queue"
)

// TestTU25FrameRender covers TU-25: boxed frames from 80 columns, title lines at 44, heavy focus, ASCII glyphs.
// see SCENARIOS TU-25
func TestTU25FrameRender(t *testing.T) {
	body := []string{lineOne, lineTwo}
	cases := []struct {
		name string
		f    Frame
		want []string
	}{
		{"44 unfocused unicode", Frame{Title: "Queue · 7 more", Width: 44, Glyphs: UnicodeGlyphs()},
			[]string{"─ Queue · 7 more ───────────────────────────", lineOne, lineTwo}},
		{"44 focused unicode", Frame{Title: "Queue · 7 more", Focused: true, Width: 44, Glyphs: UnicodeGlyphs()},
			[]string{"━ Queue · 7 more ━━━━━━━━━━━━━━━━━━━━━━━━━━━", lineOne, lineTwo}},
		{"44 focused ascii", Frame{Title: "Question", Focused: true, Width: 44, Glyphs: ASCIIGlyphs()},
			[]string{"= Question =================================", lineOne, lineTwo}},
		{"44 unfocused ascii", Frame{Title: titleQueue, Width: 44, Glyphs: ASCIIGlyphs()},
			[]string{"- Queue " + strings.Repeat("-", 36), lineOne, lineTwo}},
		{"80 unfocused unicode", Frame{Title: titleQueue, Width: 80, Boxed: true, Glyphs: UnicodeGlyphs()},
			[]string{"┌─ Queue ──────────────────────────────────────────────────────────────────────┐",
				"│ one" + strings.Repeat(" ", 74) + "│", "│ two" + strings.Repeat(" ", 74) + "│",
				"└──────────────────────────────────────────────────────────────────────────────┘"}},
		{"80 focused unicode", Frame{Title: titleQueue, Focused: true, Width: 80, Boxed: true, Glyphs: UnicodeGlyphs()},
			[]string{"┏━ Queue " + strings.Repeat("━", 70) + "┓",
				"┃ one" + strings.Repeat(" ", 74) + "┃", "┃ two" + strings.Repeat(" ", 74) + "┃",
				"┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛"}},
		{"80 focused ascii", Frame{Title: titleQueue, Focused: true, Width: 80, Boxed: true, Glyphs: ASCIIGlyphs()},
			[]string{"+= Queue " + strings.Repeat("=", 70) + "+",
				"| one" + strings.Repeat(" ", 74) + "|", "| two" + strings.Repeat(" ", 74) + "|",
				"+" + strings.Repeat("=", 78) + "+"}},
		{"120 unfocused unicode", Frame{Title: "Log", Width: 120, Boxed: true, Glyphs: UnicodeGlyphs()},
			[]string{"┌─ Log " + strings.Repeat("─", 112) + "┐",
				"│ one" + strings.Repeat(" ", 114) + "│", "│ two" + strings.Repeat(" ", 114) + "│",
				"└" + strings.Repeat("─", 118) + "┘"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.f.Render(body)
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("Render mismatch (-want +got):\n%s", diff)
			}
			for i, l := range got {
				if (c.f.Boxed || i == 0) && lipgloss.Width(l) != c.f.Width {
					t.Errorf("line %d is %d cells, frame width %d", i, lipgloss.Width(l), c.f.Width)
				}
			}
		})
	}
}

// see SCENARIOS TU-25
func TestTU25LongTitleIsCutWithEllipsis(t *testing.T) {
	long := strings.Repeat("title ", 30)
	for _, boxed := range []bool{false, true} {
		for _, g := range []Glyphs{UnicodeGlyphs(), ASCIIGlyphs()} {
			f := Frame{Title: long, Focused: true, Width: 44, Boxed: boxed, Glyphs: g}
			top := f.Render(nil)[0]
			if lipgloss.Width(top) != 44 || !strings.Contains(top, g.Ellipsis) {
				t.Errorf("boxed=%v: top line %q is %d cells or lacks the ellipsis %q", boxed, top, lipgloss.Width(top), g.Ellipsis)
			}
		}
	}
}
