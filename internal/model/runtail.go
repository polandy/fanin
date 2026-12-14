package model

import (
	"strings"
	"unicode/utf8"
)

const (
	// RunTailLines is how many lines of its pane tail a run keeps once it ended; a handover carries the same lines.
	RunTailLines = 40
	// RunHintCap is the most bytes of a task hint a run row stores (SCENARIOS SQ-34).
	RunHintCap = 8 * 1024
)

// LastLines returns the last n non-blank lines of text, in order.
func LastLines(text string, n int) string {
	var out []string
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			out = append([]string{lines[i]}, out...)
		}
	}
	return strings.Join(out, "\n")
}

// CapHint cuts hint to RunHintCap bytes at a rune boundary.
func CapHint(hint string) string {
	if len(hint) <= RunHintCap {
		return hint
	}
	cut := hint[:RunHintCap]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// StoredHint is the hint a run row keeps and whether the run reads the task's prompt instead: a non-empty hint equal
// to the prompt (or its capped form) is not stored; any other hint, empty included, is, capped at RunHintCap
// (SCENARIOS SQ-40).
func StoredHint(hint, prompt string) (stored string, isPrompt bool) {
	if hint != "" && (hint == prompt || hint == CapHint(prompt)) {
		return "", true
	}
	return CapHint(hint), false
}
