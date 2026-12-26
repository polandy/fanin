// Package screen reads a claude worker's screen text: dialogs, the live footer, stalls and last words.
package screen

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Screen text is read only to spot dialogs, stalls and live background work, never for a result (concept C-REPORT).

// The screen regions the observers look at.
const (
	// DialogLines is how many bottom lines are shown of a page without readable options.
	DialogLines = 30
	// FooterLines is how many bottom lines hold claude's live footer (see SCENARIOS AW-3).
	FooterLines = 4
	// LastWordsLines is how many lines above the input box are a worker's last words (see SCENARIOS AW-12).
	LastWordsLines = 5
	// DialogLimit caps a dialog's text in runes (see SCENARIOS AW-2).
	DialogLimit = 400
)

// The claude screen marks the observer reads.
const (
	inputMark     = "❯"
	inputHint     = `Try "`
	statusLine    = "esc to interrupt"
	spinnerGlyphs = "✻✽✶✳✢·*⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"
	frameChars    = " │┃"
	shellWord     = "shell"
	optionSep     = " / "
	ellipsis      = "…"
	borderRule    = "─"
)

// TrustDialog is the text of claude's folder trust dialog.
const TrustDialog = "trust this folder"

var (
	// EmptyClaudeInput matches claude's input box when the prompt paste got lost.
	EmptyClaudeInput = regexp.MustCompile(`(?m)^❯( *$| Try ")`)
	// optionLine is a numbered option; group 1 is the cursor, 2 the number, 3 the text.
	optionLine = regexp.MustCompile(`^(❯\s*)?(\d+)\.\s+(\S.*)$`)
	// bgFooter is claude's count of live background work below the input box.
	bgFooter = regexp.MustCompile(`\b\d+ (?:background (?:tasks?|agents?|subagents?|shells?|monitors?)|shells?|monitors?)\b`)
	// volatile is the timers and token counts that change while nothing else does.
	volatile = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:[smh]|k? tokens)\b`)
)

// FooterKind says what live background work the footer shows.
type FooterKind int

// The footer kinds: none, a background task or agent, a background shell.
const (
	FooterNone FooterKind = iota
	FooterAgent
	FooterShell
)

// lines splits text into lines without trailing blanks or trailing blank lines.
func lines(text string) []string {
	ls := strings.Split(text, "\n")
	for i, l := range ls {
		ls[i] = strings.TrimRightFunc(l, unicode.IsSpace)
	}
	for len(ls) > 0 && ls[len(ls)-1] == "" {
		ls = ls[:len(ls)-1]
	}
	return ls
}

func bottom(ls []string, n int) []string { return ls[max(0, len(ls)-n):] }

// unframe drops the box frame and the indent around a line.
func unframe(l string) string { return strings.Trim(l, frameChars) }

// isBorder reports a box border: box-drawing runes only, or a rule with a title in it (claude --name).
func isBorder(l string) bool {
	l = strings.TrimSpace(l)
	if l == "" {
		return false
	}
	if strings.HasPrefix(l, borderRule) && strings.HasSuffix(l, borderRule) {
		return true
	}
	for _, r := range l {
		if r < '─' || r > '╿' {
			return false
		}
	}
	return true
}

// inputBox returns the index of claude's input line (a ❯ line right below a border), or -1.
func inputBox(ls []string) int {
	for i := len(ls) - 1; i > 0; i-- {
		if strings.HasPrefix(unframe(ls[i]), inputMark) && isBorder(ls[i-1]) {
			return i
		}
	}
	return -1
}

// dialog is a numbered option list with claude's cursor, found in lines.
type dialog struct {
	lines        []string
	first        int
	question     string
	opts, labels []string
}

// findDialog reads the last option list of ls; it has no labels when there is none. A numbered list
// without claude's ❯ cursor is no dialog.
func findDialog(ls []string) dialog {
	d, cursor := dialog{lines: ls, first: -1}, false
	for i, l := range ls {
		m := optionLine.FindStringSubmatch(unframe(l))
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		switch {
		case n == 1:
			d.opts, d.labels, d.first, cursor = nil, nil, i, false
		case n != len(d.opts)+1:
			continue
		}
		cursor = cursor || m[1] != ""
		d.opts, d.labels = append(d.opts, m[2]+". "+m[3]), append(d.labels, m[3])
	}
	if !cursor || len(d.opts) < 2 {
		return dialog{}
	}
	for i := d.first - 1; i >= 0; i-- {
		if q := unframe(ls[i]); q != "" && !isBorder(q) {
			d.question = q
			break
		}
	}
	return d
}

// text is the question and its numbered options, cut to DialogLimit.
func (d dialog) text() string {
	t := strings.Join(d.opts, optionSep)
	if d.question != "" {
		t = d.question + " " + t
	}
	if r := []rune(t); len(r) > DialogLimit {
		t = string(r[:DialogLimit])
	}
	return t
}

// LiveFooter reports background work named in the bottom lines only; an old footer up the scrollback does not count.
func LiveFooter(text string) FooterKind {
	kind := FooterNone
	for _, l := range bottom(lines(text), FooterLines) {
		m := bgFooter.FindString(l)
		switch {
		case m == "":
		case strings.Contains(m, shellWord):
			return FooterShell
		default:
			kind = FooterAgent
		}
	}
	return kind
}

// Fingerprint is the pane without its spinner line and timers, so only real output changes it (see SCENARIOS AW-4).
func Fingerprint(text string) string {
	var keep []string
	for _, l := range lines(text) {
		t := strings.TrimSpace(l)
		if strings.Contains(t, statusLine) || (t != "" && strings.ContainsRune(spinnerGlyphs, []rune(t)[0]) && strings.Contains(t, ellipsis)) {
			continue
		}
		keep = append(keep, volatile.ReplaceAllString(l, ""))
	}
	return strings.Join(keep, "\n")
}

// LastWords is the last non-empty lines above the input box, so the box and the footer are dropped (see SCENARIOS AW-12).
func LastWords(text string) string {
	ls := lines(text)
	if i := inputBox(ls); i > 0 {
		ls = ls[:i-1]
	}
	var words []string
	for j := len(ls) - 1; j >= 0 && len(words) < LastWordsLines; j-- {
		if strings.TrimSpace(ls[j]) != "" {
			words = append(words, ls[j])
		}
	}
	slices.Reverse(words)
	return strings.Join(words, "\n")
}

// Unsent reports fanin's text still in claude's input box: a paste placeholder, or box text that starts sent. A grey
// suggestion or the owner's own typing is neither (see SCENARIOS AW-8, AW-48).
func Unsent(text, sent string) bool {
	typed, pasted := boxInput(text)
	return pasted || (typed != "" && strings.HasPrefix(squeeze(sent), squeeze(typed)))
}

// Collapsed reports fanin's text in claude's input box as one whole paste, safe to submit with Enter: claude's paste
// placeholder, or all of sent inline. A box with only the start of sent is a half paste (see SCENARIOS AW-63).
func Collapsed(text, sent string) bool {
	typed, pasted := boxInput(text)
	return pasted || (typed != "" && squeeze(typed) == squeeze(sent))
}

// boxInput is the text typed in the input box without hc's envelope, and whether it is a paste placeholder; with no
// box in sight only a placeholder on an input line counts.
func boxInput(text string) (string, bool) {
	ls := lines(text)
	i := inputBox(ls)
	if i < 0 {
		return "", pasteLeft(bottom(ls, pasteLines))
	}
	typed := strings.TrimSpace(hcEnvelope.ReplaceAllString(boxText(ls[i:]), ""))
	return typed, pastePlaceholder.MatchString(typed)
}

// pasteLines is how far up the pane the placeholder of a paste left in the input line is looked for.
const pasteLines = 6

// pastePlaceholder is claude's text for a pasted block, e.g. `[Pasted text #1 +42 lines]`.
var pastePlaceholder = regexp.MustCompile(`^\[Pasted text #\d+( \+\d+ lines)?\]`)

// hcEnvelope is the wrapper hc puts around text sent from inside another hc terminal.
var hcEnvelope = regexp.MustCompile(`^<hc from="[^"]*">|</hc>$`)

// pasteLeft reports a paste placeholder on an input line, found without the frame claude draws around the box.
func pasteLeft(ls []string) bool {
	for _, l := range ls {
		if typed, ok := strings.CutPrefix(unframe(l), inputMark); ok && pastePlaceholder.MatchString(strings.TrimSpace(typed)) {
			return true
		}
	}
	return false
}

// boxText is the text in the input box from its ❯ line down to its bottom border, wrapped lines joined.
func boxText(ls []string) string {
	parts := []string{strings.TrimPrefix(unframe(ls[0]), inputMark)}
	for _, l := range ls[1:] {
		if isBorder(l) {
			break
		}
		parts = append(parts, unframe(l))
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// squeeze drops all white space, so text wrapped in the box compares with the text sent.
func squeeze(s string) string { return strings.Join(strings.Fields(s), "") }
