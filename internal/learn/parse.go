// Package learn keeps a project's lessons memory: it parses the `## Lessons` section a worker writes into its PR,
// screens each entry, stores it with its provenance and renders the memory into worker prompts and learn-task
// evidence (SCENARIOS RC-7 to RC-14).
package learn

import (
	"regexp"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// The caps of a PR's Lessons section (SCENARIOS RC-8).
const (
	// MaxEntries is the most entries one PR adds; later ones are dropped as malformed.
	MaxEntries = 3
	// MaxField is the most runes of a one-line field; a longer one makes the entry malformed.
	MaxField = 300
	// MaxExampleLines is the most lines of a bad or good example; later lines are cut.
	MaxExampleLines = 3
)

// The field keys of an entry.
const (
	KeyCause   = "cause"
	KeyRule    = "rule"
	KeyWhy     = "why"
	KeyBad     = "bad"
	KeyGood    = "good"
	KeyTrigger = "trigger"
	KeyCheck   = "check"
)

// CheckNone is the check value of a lesson no command can catch.
const CheckNone = "none"

const cut = "..."

var (
	headingRe  = regexp.MustCompile(`(?i)^##\s+lessons\s*$`)
	sectionEnd = regexp.MustCompile(`^#{1,2}\s`)
	itemRe     = regexp.MustCompile(`^(\s*)[-*]\s+([a-z]+):\s*(.*)$`)
	fieldRe    = regexp.MustCompile(`^(\s+)([a-z]+):\s*(.*)$`)
)

// Lesson is one well-formed entry of a PR's Lessons section.
type Lesson struct {
	Cause                                model.RedCause
	Rule, Why, Bad, Good, Trigger, Check string
}

// raw is one entry as written: its fields in order and whether a line of it broke the format.
type raw struct {
	fields map[string]string
	last   string
	indent int
	broken bool
}

// Parse reads the `## Lessons` section of a PR body: the first MaxEntries well-formed entries and the number of
// entries it dropped as malformed. A body without the section has neither (SCENARIOS RC-8, RC-12).
func Parse(body string) (lessons []Lesson, malformed int) {
	var entries []*raw
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if !in {
			in = headingRe.MatchString(strings.TrimSpace(line))
			continue
		}
		if sectionEnd.MatchString(line) {
			break
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if m := itemRe.FindStringSubmatch(line); m != nil {
			e := &raw{fields: map[string]string{}, indent: len(m[1])}
			e.add(m[2], m[3])
			entries = append(entries, e)
			continue
		}
		if len(entries) == 0 {
			continue
		}
		entries[len(entries)-1].line(line)
	}
	for _, e := range entries {
		l, ok := e.lesson()
		if !ok || len(lessons) >= MaxEntries {
			malformed++
			continue
		}
		lessons = append(lessons, l)
	}
	return lessons, malformed
}

func (e *raw) add(key, value string) {
	if _, dup := e.fields[key]; dup || !known(key) {
		e.broken = true
		return
	}
	e.fields[key], e.last = strings.TrimSpace(value), key
}

// line takes one more line of the entry: a field, or a further line of a bad or good example.
func (e *raw) line(line string) {
	if m := fieldRe.FindStringSubmatch(line); m != nil && known(m[2]) {
		e.add(m[2], m[3])
		return
	}
	if e.last != KeyBad && e.last != KeyGood {
		e.broken = true
		return
	}
	text := strings.TrimRight(line, " \t")
	for i := 0; i < e.indent+4 && strings.HasPrefix(text, " "); i++ {
		text = text[1:]
	}
	if e.fields[e.last] == "" {
		e.fields[e.last] = text
		return
	}
	e.fields[e.last] += "\n" + text
}

func known(key string) bool {
	switch key {
	case KeyCause, KeyRule, KeyWhy, KeyBad, KeyGood, KeyTrigger, KeyCheck:
		return true
	}
	return false
}

// lesson checks the entry: a known lesson cause, a rule and a check, one-line fields within MaxField; examples
// are cut to MaxExampleLines lines of MaxField runes.
func (e *raw) lesson() (Lesson, bool) {
	f := e.fields
	l := Lesson{Cause: model.RedCause(f[KeyCause]), Rule: f[KeyRule], Why: f[KeyWhy], Trigger: f[KeyTrigger],
		Check: f[KeyCheck], Bad: example(f[KeyBad]), Good: example(f[KeyGood])}
	if e.broken || !l.Cause.Lesson() || l.Rule == "" || l.Check == "" {
		return Lesson{}, false
	}
	for _, s := range []string{l.Rule, l.Why, l.Trigger, l.Check} {
		if len([]rune(s)) > MaxField {
			return Lesson{}, false
		}
	}
	if strings.EqualFold(l.Check, CheckNone) {
		l.Check = ""
	}
	return l, true
}

// example cuts s to MaxExampleLines lines of at most MaxField runes each.
func example(s string) string {
	lines := strings.Split(strings.Trim(s, "\n"), "\n")
	if len(lines) > MaxExampleLines {
		lines = lines[:MaxExampleLines]
	}
	for i, l := range lines {
		if r := []rune(l); len(r) > MaxField {
			lines[i] = string(r[:MaxField-len(cut)]) + cut
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
