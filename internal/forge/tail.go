package forge

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrTextMax is the most bytes of a forge's stderr or body that an error or event carries.
const ErrTextMax = 512

// truncMark ends a bounded text that was cut.
const truncMark = "…"

// BoundText returns s trimmed, with every non-printable rune dropped, cut to ErrTextMax bytes.
func BoundText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) <= ErrTextMax {
		return s
	}
	cut := ErrTextMax
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + truncMark
}
