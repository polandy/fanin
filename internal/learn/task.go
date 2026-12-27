// Package learn turns a red cause that recurs in one project into the text of a learn task and checks a learn PR's
// body (see SCENARIOS LR-1 to LR-8; spec in docs/dev/spec/learn.md).
package learn

import (
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// MaxExcerpt is the most runes of one evidence excerpt.
const MaxExcerpt = 300

// Title is the learn task's title for cause.
func Title(cause model.RedCause) string {
	if cause.Intervention() {
		return "learn: automate the recurring owner workaround " + string(cause)
	}
	return "learn: prevent recurring " + string(cause) + " reds"
}

//go:embed task.md
var taskTemplate string

//go:embed task_intervention.md
var interventionTemplate string

// timeLayout is how an intervention line shows its time.
const timeLayout = time.RFC3339

// secretResidue matches what still looks like a secret after forge.Redact: a private key block or a long opaque
// token that mixes upper case, lower case and digits (a hex SHA has no upper case, so it stays).
var (
	keyBlockRe = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY`)
	opaqueRe   = regexp.MustCompile(`[A-Za-z0-9+/_=-]{32,}`)
	upperRe    = regexp.MustCompile(`[A-Z]`)
	lowerRe    = regexp.MustCompile(`[a-z]`)
	digitRe    = regexp.MustCompile(`[0-9]`)
)

// Excerpt is text redacted, on one line and cut to MaxExcerpt runes; ok is false when it still looks like a secret.
func Excerpt(text string) (string, bool) {
	s := strings.Join(strings.Fields(forge.Redact(text)), " ")
	if keyBlockRe.MatchString(s) {
		return "", false
	}
	for _, tok := range opaqueRe.FindAllString(s, -1) {
		if upperRe.MatchString(tok) && lowerRe.MatchString(tok) && digitRe.MatchString(tok) {
			return "", false
		}
	}
	if r := []rune(s); len(r) > MaxExcerpt {
		s = string(r[:MaxExcerpt-1]) + "…"
	}
	return s, true
}

// VerdictLines renders one line per red verdict, "- task <id>, PR #<n>: <excerpt>", and counts the excerpts dropped.
func VerdictLines(rows []model.RedEvidence) (lines []string, dropped int) {
	for _, r := range rows {
		ex, ok := Excerpt(r.Text)
		if !ok {
			dropped++
			continue
		}
		if ex == "" {
			ex = "no text"
		}
		ref := "no PR"
		if r.PR > 0 {
			ref = "PR #" + strconv.Itoa(r.PR)
		}
		lines = append(lines, fmt.Sprintf("- task %s, %s: %s", r.TaskID, ref, ex))
	}
	return lines, dropped
}

// Vars fill the learn task template.
type Vars struct {
	Project      string
	Cause        model.RedCause
	Count        int // distinct tasks
	Hits         int // every red or workaround, as the stats count them
	Threshold    int
	Window       time.Duration
	AllowedPaths []string
	Evidence     []model.RedEvidence
	// Lessons is the project's lessons memory; the entries of Cause follow the verdicts.
	Lessons []model.LearnEntry
	// Interventions are the newest owner workarounds of Cause, newest first, when Cause is a workaround kind.
	Interventions []model.InterventionRow
}

// InterventionLines renders one line per owner workaround, "- task <id>, <time>, <command>".
func InterventionLines(rows []model.InterventionRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, fmt.Sprintf("- task %s, %s, %s", r.TaskID, r.At.UTC().Format(timeLayout),
			model.InterventionCommand(r.Kind)))
	}
	return out
}

// Text renders the learn task text of v and how many evidence excerpts it dropped (SCENARIOS LR-3, LR-4).
func Text(v Vars) (string, int) {
	if v.Cause.Intervention() {
		return strings.NewReplacer("{{CAUSE}}", string(v.Cause), "{{PROJECT}}", v.Project,
			"{{COUNT}}", strconv.Itoa(v.Count), "{{THRESHOLD}}", strconv.Itoa(v.Threshold), "{{WINDOW}}", Span(v.Window),
			"{{PATHS}}", pathsText(v.AllowedPaths), "{{EVIDENCE}}",
			strings.Join(InterventionLines(v.Interventions), "\n")).Replace(interventionTemplate), 0
	}
	lines, dropped := VerdictLines(v.Evidence)
	ev := strings.Join(lines, "\n")
	if ev == "" {
		ev = "- none readable"
	}
	note := ""
	if dropped > 0 {
		note = fmt.Sprintf(" %d excerpt(s) were left out because they still looked like a secret after redaction.", dropped)
	}
	paths := pathsText(v.AllowedPaths)
	return strings.NewReplacer("{{CAUSE}}", string(v.Cause), "{{PROJECT}}", v.Project,
		"{{COUNT}}", strconv.Itoa(v.Count), "{{THRESHOLD}}", strconv.Itoa(v.Threshold),
		"{{WINDOW}}", Span(v.Window), "{{PATHS}}", paths, "{{DROPPED}}", note, "{{EVIDENCE}}", ev, "{{LESSONS}}", lessons(v)).Replace(taskTemplate), dropped
}

// lessons is the fenced block of the stored lessons of v.Cause, after a blank line; "" when there are none.
func lessons(v Vars) string {
	if block := Evidence(v.Lessons, v.Cause); block != "" {
		return "\n" + block
	}
	return ""
}

// Span renders d in days when it is whole days, else as a duration.
func Span(d time.Duration) string {
	const day = 24 * time.Hour
	if d > 0 && d%day == 0 {
		return strconv.Itoa(int(d/day)) + "d"
	}
	return d.String()
}

// State is what the learn rows of one project and cause allow now.
type State int

// The states of Decide.
const (
	// Count means no learn task is open or cooling down: count the reds since Since.
	Count State = iota
	// Open means a learn task of the cause has not ended: neither terminal nor failed.
	Open
	// Cooldown means a learn task of the cause merged, or ended without a merge, inside the window.
	Cooldown
)

// Decide reads the learn rows of one project and cause at now with window: an open task, a cooldown, or Count with
// the start of the counter, the later of the window start and the last merge (SCENARIOS LR-2, LR-5).
func Decide(rows []model.LearnRow, now time.Time, window time.Duration) (State, time.Time) {
	since := now.Add(-window)
	for _, r := range rows {
		if !r.State.Terminal() && r.State != model.TaskFailed {
			return Open, time.Time{}
		}
		if (r.Merged() && r.MergedAt.After(since)) || (!r.Merged() && r.CreatedAt.After(since)) {
			return Cooldown, time.Time{}
		}
	}
	for _, r := range rows {
		if r.Merged() && r.MergedAt.After(since) {
			since = r.MergedAt
		}
	}
	return Count, since
}

var (
	learnedHeadingRe = regexp.MustCompile(`(?im)^#{2}\s+Learned\s*$`)
	sectionHeadingRe = regexp.MustCompile(`(?m)^#{1,6}\s`)
	effectRe         = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?Expected effect:\s*(.+)$`)
)

// Missing lists what the body of a learn PR for cause lacks: the "## Learned" section, its "Expected effect:" line
// naming cause, and the Learned-Cause trailer; none is an empty list (SCENARIOS LR-8).
func Missing(body string, cause model.RedCause) []string {
	var out []string
	body = strings.ReplaceAll(body, "\r\n", "\n")
	loc := learnedHeadingRe.FindStringIndex(body)
	if loc == nil {
		out = append(out, "a \"## Learned\" section")
	} else {
		section := body[loc[1]:]
		if next := sectionHeadingRe.FindStringIndex(section); next != nil {
			section = section[:next[0]]
		}
		m := effectRe.FindStringSubmatch(section)
		if m == nil || !strings.Contains(m[1], string(cause)) {
			out = append(out, "the line \"Expected effect: "+string(cause)+" hits fewer than <n> tasks per window\" "+
				"in the Learned section")
		}
	}
	found := false
	for _, t := range forge.BodyTrailers(body) {
		if strings.EqualFold(t.Key, model.TrailerLearnedCause) && strings.TrimSpace(t.Value) == string(cause) {
			found = true
		}
	}
	if !found {
		out = append(out, "the trailer \""+model.TrailerLearnedCause+": "+string(cause)+"\" as the last paragraph")
	}
	return out
}

// pathsText names the allowed paths of a learn task, or the key that sets them.
func pathsText(paths []string) string {
	if len(paths) == 0 {
		return "the paths learn.allowed_paths names"
	}
	return strings.Join(paths, ", ")
}
