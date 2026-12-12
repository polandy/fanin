package tui

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// Environment switches of the colour profile and the glyph set.
const (
	envTerm    = "TERM"
	termDumb   = "dumb"
	envNoColor = "NO_COLOR"
)

// Meaning is one of the six things a colour says; colour only adds to an icon and a word.
type Meaning int

// The six palette meanings.
const (
	Attention Meaning = iota
	Running
	Waiting
	Done
	Error
	Accent
)

// Meanings lists the palette in its table order.
var Meanings = []Meaning{Attention, Running, Waiting, Done, Error, Accent}

// shade names one meaning's value per colour profile.
type shade struct {
	dark, light lipgloss.CompleteColor
}

func c(trueColor, c256, c16 string) lipgloss.CompleteColor {
	return lipgloss.CompleteColor{TrueColor: trueColor, ANSI256: c256, ANSI: c16}
}

var shades = map[Meaning]shade{
	Attention: {dark: c("#f5c542", "221", "3"), light: c("#9a5b00", "94", "3")},
	Running:   {dark: c("#6fa8ff", "111", "4"), light: c("#1f4fb8", "25", "4")},
	Waiting:   {dark: c("#8a8f98", "245", "8"), light: c("#6b7076", "242", "8")},
	Done:      {dark: c("#5fd38a", "78", "2"), light: c("#1b7a3e", "29", "2")},
	Error:     {dark: c("#ff6b6b", "203", "1"), light: c("#b3261e", "124", "1")},
	Accent:    {dark: c("#39d0e0", "80", "6"), light: c("#0c7d8c", "30", "6")},
}

// Focus background tints behind the focused line in 256 and TrueColor profiles.
var (
	focusDark  = c("#1f2d33", "236", "")
	focusLight = c("#d8f0f3", "195", "")
)

// Palette paints text by meaning for one colour profile.
type Palette struct {
	r *lipgloss.Renderer
}

// NewPalette returns a palette on r, which holds the colour profile and the background.
func NewPalette(r *lipgloss.Renderer) Palette { return Palette{r: r} }

// ASCIIPalette returns the colour-free palette of the goldens.
func ASCIIPalette() Palette {
	r := lipgloss.NewRenderer(nil)
	r.SetColorProfile(termenv.Ascii)
	return Palette{r: r}
}

// ColorProfilePalette returns a palette forced to profile on a dark background.
func ColorProfilePalette(profile termenv.Profile) Palette {
	r := lipgloss.NewRenderer(nil)
	r.SetColorProfile(profile)
	r.SetHasDarkBackground(true)
	return Palette{r: r}
}

// Plain reports whether the palette emits no colour.
func (p Palette) Plain() bool { return p.r.ColorProfile() == termenv.Ascii }

func (p Palette) color(m Meaning) lipgloss.TerminalColor {
	s := shades[m]
	return lipgloss.CompleteAdaptiveColor{Light: s.light, Dark: s.dark}
}

// Paint colours s in the meaning m; plain palettes return s unchanged.
func (p Palette) Paint(m Meaning, s string) string {
	if p.Plain() || s == "" {
		return s
	}
	return p.r.NewStyle().Foreground(p.color(m)).Render(s)
}

// Focus marks the focused line: reverse in 16 colours, a tint in 256 and TrueColor, nothing when plain.
func (p Palette) Focus(s string) string {
	switch p.r.ColorProfile() {
	case termenv.Ascii:
		return s
	case termenv.ANSI:
		return p.r.NewStyle().Reverse(true).Render(s)
	default:
		bg := lipgloss.CompleteAdaptiveColor{Light: focusLight, Dark: focusDark}
		return p.r.NewStyle().Background(bg).Render(s)
	}
}

// PaletteFor builds the palette of the real output: ASCII under NO_COLOR or TERM=dumb, else detected.
func PaletteFor(r *lipgloss.Renderer, getenv func(string) string) Palette {
	if getenv(envNoColor) != "" || getenv(envTerm) == termDumb {
		r.SetColorProfile(termenv.Ascii)
	}
	return Palette{r: r}
}
