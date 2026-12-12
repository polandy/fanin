package tui

import (
	"strings"
)

// Rule is the set of characters of one line weight.
type Rule struct {
	H, V, TL, TR, BL, BR string
}

// Glyphs is every non-letter character the TUI draws, in Unicode or in the ASCII fallback.
type Glyphs struct {
	Light, Heavy Rule
	Focus        string
	Queued       string
	Running      string
	Gating       string
	Asks         string
	Done         string
	Paused       string
	Blocked      string
	Failed       string
	Merging      string
	Warn         string
	Closed       string
	Open         string
	Live         string
	Reconnecting string
	Offline      string
	BarFull      string
	BarEmpty     string
	Ellipsis     string
	Sep          string
}

// UnicodeGlyphs returns the default character set.
func UnicodeGlyphs() Glyphs {
	return Glyphs{
		Light:   Rule{H: "─", V: "│", TL: "┌", TR: "┐", BL: "└", BR: "┘"},
		Heavy:   Rule{H: "━", V: "┃", TL: "┏", TR: "┓", BL: "┗", BR: "┛"},
		Focus:   "▶",
		Queued:  "◌",
		Running: "▶",
		Gating:  "◆",
		Asks:    "?",
		Done:    "✓",
		Paused:  "‖",
		Blocked: "⊘",
		Failed:  "✕",
		Merging: "»",
		Warn:    "⚠",
		Closed:  "▸",
		Open:    "▾",
		Live:    "●", Reconnecting: "◌", Offline: "✕",
		BarFull: "█", BarEmpty: "░",
		Ellipsis: "…",
		Sep:      "·",
	}
}

// ASCIIGlyphs returns the fallback for terminals without UTF-8, TERM=dumb and --ascii.
func ASCIIGlyphs() Glyphs {
	return Glyphs{
		Light:   Rule{H: "-", V: "|", TL: "+", TR: "+", BL: "+", BR: "+"},
		Heavy:   Rule{H: "=", V: "|", TL: "+", TR: "+", BL: "+", BR: "+"},
		Focus:   ">",
		Queued:  "o",
		Running: "*",
		Gating:  "#",
		Asks:    "?",
		Done:    "+",
		Paused:  "=",
		Blocked: "-",
		Failed:  "x",
		Merging: "^",
		Warn:    "!",
		Closed:  ">",
		Open:    "v",
		Live:    "@", Reconnecting: "~", Offline: "x",
		BarFull: "#", BarEmpty: ".",
		Ellipsis: "..",
		Sep:      ".",
	}
}

// Locale variables that name the character set, strongest first.
var localeVars = []string{"LC_ALL", "LC_CTYPE", "LANG"}

// UTF8Locale reports whether the first set locale variable names UTF-8.
func UTF8Locale(getenv func(string) string) bool {
	for _, k := range localeVars {
		v := strings.ToLower(getenv(k))
		if v == "" {
			continue
		}
		return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
	}
	return false
}

// GlyphsFor picks the ASCII set for --ascii, TERM=dumb or a locale without UTF-8, else Unicode.
func GlyphsFor(getenv func(string) string, ascii bool) Glyphs {
	if ascii || getenv(envTerm) == termDumb || !UTF8Locale(getenv) {
		return ASCIIGlyphs()
	}
	return UnicodeGlyphs()
}
