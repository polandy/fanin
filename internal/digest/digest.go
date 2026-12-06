// Package digest reads the log of failed CI jobs into a bounded summary: job, failing step, failing test
// identifiers and a short excerpt (see SCENARIOS GH-21).
package digest

import (
	"fmt"
	"regexp"
	"strings"
)

// The bounds of a digest.
const (
	// MaxBytes is the most bytes a rendered digest takes.
	MaxBytes = 4096
	// MaxJobs is how many failing jobs a digest names.
	MaxJobs = 5
	// MaxTests is how many failing test identifiers a digest keeps.
	MaxTests = 20
	// ExcerptLines is how many trailing lines of a step's log the excerpt keeps.
	ExcerptLines = 12
	// MaxLine is the longest log line the excerpt keeps.
	MaxLine = 200
	// DefaultLintLines is fix_lint_lines when the config does not set it.
	DefaultLintLines = 60
)

// Job is one failing step of one CI job.
type Job struct {
	Name, Step string
	// Tests are the failing test identifiers the step's log names, in log order.
	Tests []string
	// Excerpt is the last lines of the step's log.
	Excerpt string
	// Findings are the lint findings of a lint or static-analysis step, one per rule and message, in log order.
	Findings []string
}

// Label is "job / step", the job alone, or empty for a log without job columns.
func (j Job) Label() string {
	switch {
	case j.Name != "" && j.Step != "":
		return j.Name + " / " + j.Step
	default:
		return j.Name + j.Step
	}
}

// Digest is the summary of a failed CI log.
type Digest struct {
	Jobs []Job
	// Unreadable is why no digest could be built, or empty.
	Unreadable string
}

// Unreadable is the digest of a log that could not be read.
func Unreadable(err error) Digest {
	return Digest{Unreadable: err.Error()}
}

var (
	timestamp  = regexp.MustCompile(`^\d{4}-\d\d-\d\dT[\d:.]+Z ?`)
	goFail     = regexp.MustCompile(`^--- FAIL: (\S+)`)
	goPkgFail  = regexp.MustCompile(`^FAIL\t(\S+)`)
	pytestFail = regexp.MustCompile(`^FAILED (\S+)`)
	lintJob    = regexp.MustCompile(`(?i)lint|vet|static|check|analy`)
	finding    = regexp.MustCompile(`^\S+\.\w+:\d+(?::\d+)?:? +(\S.*)$`)
	trailRule  = regexp.MustCompile(`\s+[(\[]([\w./-]+)[)\]]$`)
	leadRule   = regexp.MustCompile(`^([A-Z]+\d+)\b`)
	playwright = regexp.MustCompile(`^\s*\d+\) (?:\[[^\]]+\] › )?([^\s:]+):\d+(?::\d+)? › (.+?)(?: ─+)?$`)
)

type group struct {
	job      Job
	lines    []string
	pending  []string
	testSeen map[string]bool
	findSeen map[string]bool
}

// Parse builds the digest of a `gh run view --log-failed` log: tab-separated job, step and timestamped message
// per line. Lines without those columns count as one unnamed job.
func Parse(log string) Digest {
	var groups []*group
	byKey := map[[2]string]*group{}
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, step, msg := "", "", line
		if parts := strings.SplitN(line, "\t", 3); len(parts) == 3 && timestamp.MatchString(parts[2]) {
			name, step, msg = parts[0], parts[1], parts[2]
		}
		msg = timestamp.ReplaceAllString(msg, "")
		key := [2]string{name, step}
		g := byKey[key]
		if g == nil {
			g = &group{job: Job{Name: name, Step: step}, testSeen: map[string]bool{}, findSeen: map[string]bool{}}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.add(msg)
	}
	if len(groups) == 0 {
		return Digest{Unreadable: "the log is empty"}
	}
	var d Digest
	for _, g := range groups {
		d.Jobs = append(d.Jobs, g.finish())
	}
	capTests(d.Jobs)
	return d
}

func (g *group) add(msg string) {
	g.lines = append(g.lines, msg)
	g.lint(msg)
	if m := goFail.FindStringSubmatch(msg); m != nil {
		g.pending = append(g.pending, m[1])
		return
	}
	if m := goPkgFail.FindStringSubmatch(msg); m != nil {
		for _, t := range g.pending {
			g.test(m[1] + "." + t)
		}
		g.pending = nil
		return
	}
	if m := pytestFail.FindStringSubmatch(msg); m != nil {
		g.test(m[1])
	} else if m := playwright.FindStringSubmatch(msg); m != nil {
		g.test(m[1] + " › " + m[2])
	}
}

// lint keeps msg as a finding when it is a file:line message of a lint-like job or of a log without job columns.
func (g *group) lint(msg string) {
	if g.job.Label() != "" && !lintJob.MatchString(g.job.Label()) {
		return
	}
	m := finding.FindStringSubmatch(strings.TrimSpace(msg))
	if m == nil {
		return
	}
	text, rule := m[1], ""
	if r := trailRule.FindStringSubmatch(text); r != nil {
		rule = r[1]
	} else if r := leadRule.FindStringSubmatch(text); r != nil {
		rule = r[1]
	}
	key := rule + "\x00" + text
	if !g.findSeen[key] {
		g.findSeen[key] = true
		g.job.Findings = append(g.job.Findings, strings.TrimSpace(msg))
	}
}

func (g *group) test(id string) {
	if !g.testSeen[id] {
		g.testSeen[id] = true
		g.job.Tests = append(g.job.Tests, id)
	}
}

func (g *group) finish() Job {
	for _, t := range g.pending {
		g.test(t)
	}
	lines := g.lines
	if len(lines) > ExcerptLines {
		lines = lines[len(lines)-ExcerptLines:]
	}
	for i, l := range lines {
		if len(l) > MaxLine {
			lines[i] = l[:MaxLine] + "…"
		}
	}
	g.job.Excerpt = strings.Join(lines, "\n")
	return g.job
}

// capTests keeps at most MaxTests identifiers over all jobs.
func capTests(jobs []Job) {
	left := MaxTests
	for i := range jobs {
		if len(jobs[i].Tests) > left {
			jobs[i].Tests = jobs[i].Tests[:left]
		}
		left -= len(jobs[i].Tests)
	}
}

// Tests lists the failing test identifiers of every job.
func (d Digest) Tests() []string {
	var out []string
	for _, j := range d.Jobs {
		out = append(out, j.Tests...)
	}
	return out
}

// Lint lists at most max lint findings of the failing jobs, one per line, then the count of those left out; ""
// when the log has none.
func (d Digest) Lint(max int) string {
	var all []string
	for _, j := range d.Jobs {
		all = append(all, j.Findings...)
	}
	if len(all) == 0 {
		return ""
	}
	if max < 1 {
		max = DefaultLintLines
	}
	if len(all) <= max {
		return strings.Join(all, "\n")
	}
	return strings.Join(all[:max], "\n") + fmt.Sprintf("\n… and %d more findings", len(all)-max)
}

// Render writes the digest as text of at most max bytes.
func (d Digest) Render(max int) string {
	if d.Unreadable != "" {
		return cut(fmt.Sprintf("The CI log is unreadable (%s); read the failed run yourself.", d.Unreadable), max)
	}
	jobs := d.Jobs
	more := 0
	if len(jobs) > MaxJobs {
		jobs, more = jobs[:MaxJobs], len(jobs)-MaxJobs
	}
	var b strings.Builder
	share := max / len(jobs)
	for _, j := range jobs {
		b.WriteString(renderJob(j, share))
	}
	if more > 0 {
		fmt.Fprintf(&b, "… and %d more failing steps\n", more)
	}
	return cut(strings.TrimRight(b.String(), "\n"), max)
}

func renderJob(j Job, budget int) string {
	var b strings.Builder
	label := j.Label()
	if label == "" {
		label = "CI log"
	}
	b.WriteString("FAILED " + label + "\n")
	if len(j.Tests) > 0 {
		b.WriteString("  tests: " + strings.Join(j.Tests, ", ") + "\n")
	}
	head := b.String()
	if room := budget - len(head); room > 0 && j.Excerpt != "" {
		b.WriteString(cut(j.Excerpt, room))
		b.WriteString("\n")
	}
	return cut(b.String(), budget-1) + "\n"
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
