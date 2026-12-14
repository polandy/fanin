// Package textcut cuts text to a byte budget without splitting a UTF-8 character.
package textcut

import (
	"strings"
	"unicode/utf8"
)

// Head keeps at most max bytes from the start of s, ending on a rune boundary, and drops invalid UTF-8.
func Head(s string, max int) string {
	if max < 0 {
		max = 0
	}
	if len(s) > max {
		for max > 0 && !utf8.RuneStart(s[max]) {
			max--
		}
		s = s[:max]
	}
	return strings.ToValidUTF8(s, "")
}

// Tail keeps at most max bytes from the end of s, starting on a rune boundary, and drops invalid UTF-8.
func Tail(s string, max int) string {
	if max < 0 {
		max = 0
	}
	if len(s) > max {
		s = s[len(s)-max:]
		for s != "" && !utf8.RuneStart(s[0]) {
			s = s[1:]
		}
	}
	return strings.ToValidUTF8(s, "")
}
