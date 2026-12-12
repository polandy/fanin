package intake

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxTitleRunes caps the title taken from the first line of a task text.
const maxTitleRunes = 80

// TitleEllipsis marks a title intake cut from a longer first line.
const TitleEllipsis = "…"

// titleTrimSet is the punctuation a cut title never ends in, besides whitespace.
const titleTrimSet = ",;:(-"

// cutTitle returns line unchanged when it has at most maxTitleRunes runes. Otherwise it cuts at the last whitespace
// at or before maxTitleRunes-1 runes, trims trailing whitespace and punctuation of titleTrimSet and appends
// TitleEllipsis; with no whitespace in the second half of that length it cuts hard at maxTitleRunes-1 runes. The
// result never exceeds maxTitleRunes runes and is valid UTF-8.
func cutTitle(line string) string {
	r := []rune(line)
	if len(r) <= maxTitleRunes {
		return line
	}
	keep := maxTitleRunes - utf8.RuneCountInString(TitleEllipsis)
	for i := keep; i >= keep/2; i-- {
		if unicode.IsSpace(r[i]) {
			cut := strings.TrimRightFunc(string(r[:i]), func(c rune) bool {
				return unicode.IsSpace(c) || strings.ContainsRune(titleTrimSet, c)
			})
			if cut != "" {
				return cut + TitleEllipsis
			}
			break
		}
	}
	return string(r[:keep]) + TitleEllipsis
}
