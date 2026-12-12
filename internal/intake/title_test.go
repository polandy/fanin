package intake

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// TestCutTitleUI_R10 covers the word-boundary cut of a long first line (SCENARIOS UI-R10).
func TestCutTitleUI_R10(t *testing.T) {
	spaced := strings.Repeat("alpha beta ", 12)
	t.Run("short line is unchanged", func(t *testing.T) {
		if got := cutTitle("short title"); got != "short title" {
			t.Fatalf("cutTitle = %q", got)
		}
	})
	t.Run("exactly the limit is unchanged", func(t *testing.T) {
		line := strings.Repeat("a", maxTitleRunes)
		if got := cutTitle(line); got != line {
			t.Fatalf("cutTitle = %q", got)
		}
	})
	t.Run("long line cuts at a word boundary", func(t *testing.T) {
		line := strings.TrimSpace(spaced[:maxTitleRunes+20])
		got := cutTitle(line)
		if !strings.HasSuffix(got, titleEllipsis) {
			t.Fatalf("no ellipsis: %q", got)
		}
		if n := utf8.RuneCountInString(got); n > maxTitleRunes {
			t.Fatalf("rune count %d > %d", n, maxTitleRunes)
		}
		body := strings.TrimSuffix(got, titleEllipsis)
		last := []rune(body)[len([]rune(body))-1]
		if !unicode.IsLetter(last) && !unicode.IsDigit(last) {
			t.Fatalf("cut ends in %q: %q", last, got)
		}
		if !strings.HasPrefix(line, body) || line[len(body)] != ' ' {
			t.Fatalf("not a word boundary prefix: %q", got)
		}
	})
	t.Run("trailing punctuation is trimmed", func(t *testing.T) {
		line := strings.Repeat("a", 60) + " D5, (x " + strings.Repeat("b", 30)
		got := cutTitle(line)
		if strings.HasSuffix(strings.TrimSuffix(got, titleEllipsis), ",") || strings.Contains(got, ", …") {
			t.Fatalf("punctuation kept: %q", got)
		}
	})
	t.Run("no space cuts hard", func(t *testing.T) {
		got := cutTitle(strings.Repeat("x", maxTitleRunes+30))
		if n := utf8.RuneCountInString(got); n != maxTitleRunes || !strings.HasSuffix(got, titleEllipsis) {
			t.Fatalf("got %d runes: %q", n, got)
		}
	})
	t.Run("multi-byte runes stay valid", func(t *testing.T) {
		for _, line := range []string{
			strings.Repeat("äöü", 40),
			strings.Repeat("日本語 ", 40),
			strings.Repeat("a", maxTitleRunes-3) + strings.Repeat("😀", 10),
		} {
			got := cutTitle(line)
			if !utf8.ValidString(got) || utf8.RuneCountInString(got) > maxTitleRunes {
				t.Fatalf("bad cut %q", got)
			}
		}
	})
}
