package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Frame is the titled frame of one area: boxed from 80 columns, a title line at 44.
type Frame struct {
	Title   string
	Focused bool
	Width   int
	Boxed   bool
	Glyphs  Glyphs
	// Accent colours the title of a focused frame; nil leaves it plain.
	Accent func(string) string
}

func (f Frame) rule() Rule {
	if f.Focused {
		return f.Glyphs.Heavy
	}
	return f.Glyphs.Light
}

// fit cuts s to w cells with the ellipsis.
func (f Frame) fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return ansi.Truncate(s, w, f.Glyphs.Ellipsis)
}

// head is the rule piece and title in front of the fill (`─ Title `), or empty without a title.
func (f Frame) head(room int) string {
	if f.Title == "" {
		return ""
	}
	h := f.rule().H + " " + f.fit(f.Title, room-3) + " "
	if f.Focused && f.Accent != nil {
		h = f.Accent(h)
	}
	return h
}

// Render returns the area's lines; a pure function of the frame and body.
func (f Frame) Render(body []string) []string {
	r := f.rule()
	if !f.Boxed {
		head := f.head(f.Width - 1)
		fill := f.Width - lipgloss.Width(head)
		out := make([]string, 0, len(body)+1)
		out = append(out, head+strings.Repeat(r.H, max(fill, 0)))
		for _, l := range body {
			out = append(out, f.fit(l, f.Width))
		}
		return out
	}
	inner := f.Width - 2
	head := f.head(inner - 1)
	top := r.TL + head + strings.Repeat(r.H, max(inner-lipgloss.Width(head), 0)) + r.TR
	out := make([]string, 0, len(body)+2)
	out = append(out, top)
	for _, l := range body {
		l = f.fit(l, inner)
		out = append(out, r.V+l+strings.Repeat(" ", max(inner-lipgloss.Width(l), 0))+r.V)
	}
	return append(out, r.BL+strings.Repeat(r.H, max(inner, 0))+r.BR)
}
