package tui

import (
	"strings"
	"testing"

	"github.com/muesli/termenv"
)

const (
	envLang    = "LANG"
	localeUTF8 = "en_US.UTF-8"
)

func TestPaletteProfiles(t *testing.T) {
	cases := []struct {
		name    string
		profile termenv.Profile
		want    string
	}{
		{"ascii is plain", termenv.Ascii, "x"},
		{"16 colours", termenv.ANSI, "\x1b[33mx\x1b[0m"},
		{"256 colours", termenv.ANSI256, "\x1b[38;5;221mx\x1b[0m"},
		{"true colour", termenv.TrueColor, "\x1b[38;2;245;197;65mx\x1b[0m"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ColorProfilePalette(c.profile).Paint(Attention, "x"); got != c.want {
				t.Errorf("Paint(Attention) = %q, want %q", got, c.want)
			}
		})
	}
}

func TestPaletteFocus(t *testing.T) {
	if got := ColorProfilePalette(termenv.Ascii).Focus("line"); got != "line" {
		t.Errorf("ASCII focus = %q, want the line unchanged", got)
	}
	if got := ColorProfilePalette(termenv.ANSI).Focus("line"); !strings.HasPrefix(got, "\x1b[7m") {
		t.Errorf("16 colour focus = %q, want reverse video", got)
	}
	if got := ColorProfilePalette(termenv.TrueColor).Focus("line"); !strings.Contains(got, "48;2;") {
		t.Errorf("TrueColor focus = %q, want a background tint", got)
	}
}

func TestPaletteForNoColorAndDumb(t *testing.T) {
	for _, env := range []map[string]string{{"NO_COLOR": "1"}, {"TERM": "dumb"}} {
		r := ColorProfilePalette(termenv.TrueColor).r
		p := PaletteFor(r, func(k string) string { return env[k] })
		if !p.Plain() {
			t.Errorf("env %v left the palette coloured", env)
		}
	}
}

func TestGlyphsFor(t *testing.T) {
	cases := []struct {
		name  string
		env   map[string]string
		ascii bool
		want  Glyphs
	}{
		{"utf-8 locale", map[string]string{envLang: localeUTF8}, false, UnicodeGlyphs()},
		{"flag", map[string]string{envLang: localeUTF8}, true, ASCIIGlyphs()},
		{"dumb terminal", map[string]string{envLang: localeUTF8, "TERM": "dumb"}, false, ASCIIGlyphs()},
		{"C locale", map[string]string{envLang: "C"}, false, ASCIIGlyphs()},
		{"no locale", map[string]string{}, false, ASCIIGlyphs()},
		{"LC_ALL wins over LANG", map[string]string{"LC_ALL": "C", envLang: localeUTF8}, false, ASCIIGlyphs()},
		{"utf8 spelling", map[string]string{"LC_CTYPE": "de_CH.utf8"}, false, UnicodeGlyphs()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := GlyphsFor(func(k string) string { return c.env[k] }, c.ascii); got != c.want {
				t.Errorf("GlyphsFor picked %+v, want %+v", got, c.want)
			}
		})
	}
}
