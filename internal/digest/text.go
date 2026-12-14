package digest

import (
	"strings"
	"unicode/utf8"
)

// headOf keeps at most max bytes from the start of s, ending on a line when it cuts.
func headOf(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[:i+1]
	}
	for s != "" && !utf8.RuneStart(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	return s + "…\n"
}

// cut keeps at most max bytes from the end of s, never splitting a rune.
func cut(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	for s != "" && s[0]&0xC0 == 0x80 {
		s = s[1:]
	}
	return s
}

// headRunes keeps at most max bytes from the start of s, never splitting a rune.
func headRunes(s string, max int) string {
	if len(s) <= max {
		return strings.ToValidUTF8(s, "")
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return strings.ToValidUTF8(s[:max], "")
}
