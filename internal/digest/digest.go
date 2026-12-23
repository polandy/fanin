// Package digest reads the log of failed CI jobs into a bounded summary: job, failing step, failing test
// identifiers, their assertion lines and a short excerpt (see SCENARIOS GH-21, GH-52).
package digest

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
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
	// MaxAssertLines is how many assertion lines a step keeps over all its failing tests.
	MaxAssertLines = 40
	// AssertBlockLines is how many assertion lines one failing test or go message keeps.
	AssertBlockLines = 10
	// SeedFlag leads the shuffle seed go test prints; rerunning with it replays the test order.
	SeedFlag = "-test.shuffle "
	// SuspectTimeoutHint tells a fix task which test a go test timeout panic means.
	SuspectTimeoutHint = "On a go test timeout panic the hung test is the one listed under \"running tests:\"; " +
		"goroutines parked in t.Parallel() only wait for it."
)

// CutMark is the first line of a log whose start was cut away; Parse reads it as Digest.Cut (SCENARIOS GH-101).
const CutMark = "[fanin: the start of this log was cut]\n"

// The kinds of a failing step.
const (
	// KindFail is a step with failing tests or a plain failure.
	KindFail = "fail"
	// KindTimeout is a go test run that panicked with "test timed out".
	KindTimeout = "timeout"
)

// Hung is a test a go test timeout found still running.
type Hung struct {
	// Test is the identifier, package-qualified when the log names the package.
	Test string
	// Duration is how long the test had run, as go test printed it.
	Duration string
}

// Job is one failing step of one CI job.
type Job struct {
	Name, Step string
	// Kind is KindFail or KindTimeout.
	Kind string
	// Timeout is the limit go test panicked at, for a KindTimeout step.
	Timeout string
	// Hung are the tests running at the timeout, in log order.
	Hung []Hung
	// Tests are the failing test identifiers the step's log names, in log order; the hung tests for a timeout.
	Tests []string
	// Findings are the lint findings of a lint or static-analysis step, one per rule and message, in log order.
	Findings []string
	// Assertions are the lines that say why the tests failed: the message and expected/actual diff of each failing
	// test, at most MaxAssertLines.
	Assertions []string
	// Files are the test files the step's log names, as the log names them (absolute, module or repo path).
	Files []string
	// Excerpt is the last lines of the step's log; the panic line and the running tests for a timeout.
	Excerpt string
	// Errors are the distinct coverage, compiler and lint error lines of the step's log, normalised, at most
	// MaxErrors.
	Errors []string
	// FirstError is the first error line of the step's log, normalised by NormaliseError; empty when none reads as one.
	FirstError string
	// Seeds are the distinct go test -shuffle seeds the step's log printed, in log order.
	Seeds []string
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
	// Cut is true when the log was cut, so jobs or failing tests may be missing.
	Cut bool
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
	goTimeout  = regexp.MustCompile(`^panic: test timed out after (\S+)`)
	goRunning  = regexp.MustCompile(`^\s*running tests:\s*$`)
	goHung     = regexp.MustCompile(`^\s+(\S+) \(([^)]+)\)\s*$`)
	pytestFail = regexp.MustCompile(`^FAILED (\S+)`)
	goSeed     = regexp.MustCompile(regexp.QuoteMeta(SeedFlag) + `(\d+)`)
	playwright = regexp.MustCompile(`^\s*\d+\) (?:\[[^\]]+\] › )?([^\s:]+):\d+(?::\d+)? › (.+?)(?: ─+)?$`)
)

type group struct {
	job      Job
	lines    []string
	pending  []string
	testSeen map[string]bool
	findSeen map[string]bool
	// timeout lines: the panic line and the running tests block; running is true inside the block.
	block       []string
	running     bool
	hung        []Hung
	unqualified int
	// assertion block: its kind, the indent of a go message and the lines it may still keep.
	kind     int
	indent   int
	left     int
	fileSeen map[string]bool
	goFiles  []string
	// Playwright: pwWait is set after a failure header; pwCause is the first Error line that followed one.
	pwWait  bool
	pwCause string
}

// Parse builds the digest of a `gh run view --log-failed` log: tab-separated job, step and timestamped message
// per line. Lines without those columns count as one unnamed job.
func Parse(log string) Digest {
	log, isCut := strings.CutPrefix(log, CutMark)
	var groups []*group
	byKey := map[[2]string]*group{}
	for _, line := range strings.Split(log, "\n") {
		line = stripANSI(strings.TrimRight(line, "\r"))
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
			g = &group{job: Job{Name: name, Step: step}, testSeen: map[string]bool{}, findSeen: map[string]bool{}, fileSeen: map[string]bool{}}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.add(msg)
	}
	if len(groups) == 0 {
		return Digest{Unreadable: "the log is empty"}
	}
	d := Digest{Cut: isCut}
	for _, g := range groups {
		d.Jobs = append(d.Jobs, g.finish())
	}
	capTests(d.Jobs)
	return d
}

func (g *group) add(msg string) {
	g.lines = append(g.lines, msg)
	g.lint(msg)
	g.errorLines(msg)
	g.seed(msg)
	if g.timeoutLine(msg) || g.goContinued(msg) {
		return
	}
	if m := goFail.FindStringSubmatch(msg); m != nil {
		g.pending = append(g.pending, m[1])
		g.kind = blockNone
		return
	}
	if m := goPkgFail.FindStringSubmatch(msg); m != nil {
		for _, t := range g.pending {
			g.test(m[1] + "." + t)
		}
		g.pending = nil
		for i := g.unqualified; i < len(g.hung); i++ {
			g.hung[i].Test = m[1] + "." + g.hung[i].Test
		}
		g.unqualified = len(g.hung)
		for _, f := range g.goFiles {
			g.file(m[1] + "/" + f)
		}
		g.goFiles, g.kind = nil, blockNone
		return
	}
	g.assertions(msg)
}

// seed keeps the shuffle seed msg prints, once.
func (g *group) seed(msg string) {
	if m := goSeed.FindStringSubmatch(msg); m != nil && !slices.Contains(g.job.Seeds, m[1]) {
		g.job.Seeds = append(g.job.Seeds, m[1])
	}
}

// timeoutLine takes the lines of a go test timeout panic: the panic line, the "running tests:" header and the
// tests under it. Hung tests wait for a package-qualifying "FAIL\t<pkg>" line.
func (g *group) timeoutLine(msg string) bool {
	if m := goTimeout.FindStringSubmatch(msg); m != nil {
		g.job.Kind, g.job.Timeout = KindTimeout, m[1]
		g.block = append(g.block, msg)
		g.running = false
		return true
	}
	if g.job.Kind != KindTimeout {
		return false
	}
	switch m := goHung.FindStringSubmatch(msg); {
	case goRunning.MatchString(msg):
		g.block = append(g.block, msg)
		g.running = true
		return true
	case g.running && m != nil:
		g.block = append(g.block, msg)
		g.hung = append(g.hung, Hung{Test: m[1], Duration: m[2]})
		return true
	}
	g.running = false
	return false
}

func (g *group) finish() Job {
	lines := g.lines
	g.job.FirstError = cmp.Or(g.pwCause, firstError(lines))
	if g.job.Kind == KindTimeout {
		for _, h := range g.hung {
			g.job.Hung = append(g.job.Hung, h)
			g.test(h.Test)
		}
		lines = g.block
	} else {
		g.job.Kind = KindFail
		for _, t := range g.pending {
			g.test(t)
		}
		for _, f := range g.goFiles {
			g.file(f)
		}
	}
	if len(lines) > ExcerptLines {
		lines = lines[len(lines)-ExcerptLines:]
	}
	for i, l := range lines {
		if len(l) > MaxLine {
			lines[i] = headRunes(l, MaxLine) + "…"
		}
	}
	g.job.Excerpt = strings.Join(lines, "\n")
	return g.job
}

// Tests lists the failing test identifiers of every job.
func (d Digest) Tests() []string {
	var out []string
	for _, j := range d.Jobs {
		out = append(out, j.Tests...)
	}
	return out
}

// Cause names what failed, independent of the order of the log.
type Cause struct {
	// Checks are the sorted, distinct job labels of the failing steps.
	Checks []string
	// Kind is KindTimeout when any step timed out, else KindFail.
	Kind string
	// Tests are the sorted, distinct failing or hung test identifiers.
	Tests []string
}

// Cause is the cause of the failure the digest describes.
func (d Digest) Cause() Cause {
	c := Cause{Kind: KindFail}
	for _, j := range d.Jobs {
		if j.Kind == KindTimeout {
			c.Kind = KindTimeout
		}
		if l := j.Label(); l != "" {
			c.Checks = append(c.Checks, l)
		}
	}
	c.Tests = d.Tests()
	slices.Sort(c.Checks)
	slices.Sort(c.Tests)
	c.Checks, c.Tests = slices.Compact(c.Checks), slices.Compact(c.Tests)
	return c
}

// Key is one stable string for the cause, equal for the same checks, kind and tests in any order.
func (c Cause) Key() string {
	return c.Kind + "\n" + strings.Join(c.Checks, "\n") + "\n\n" + strings.Join(c.Tests, "\n")
}

// headline is the line a timeout step opens the digest with: the limit, the hung tests and how long each ran.
func (j Job) headline() string {
	hung := make([]string, len(j.Hung))
	for i, h := range j.Hung {
		hung[i] = h.Test + " (" + h.Duration + ")"
	}
	line := "TIMEOUT: go test timed out after " + j.Timeout
	if l := j.Label(); l != "" {
		line += " in " + l
	}
	if len(hung) == 0 {
		return line + "; the log names no running test"
	}
	return line + "; hung: " + strings.Join(hung, ", ")
}

// Render writes the digest as text of at most max bytes; a timeout's headline comes first.
func (d Digest) Render(max int) string {
	if d.Unreadable != "" {
		return cut(fmt.Sprintf("The CI log is unreadable (%s); read the failed run yourself.", d.Unreadable), max)
	}
	head := d.headlines(max * 3 / 4)
	max -= len(head)
	return head + d.renderJobs(max)
}

// headlines is the timeout headline of every timing-out step and the hint once, within max bytes.
func (d Digest) headlines(max int) string {
	var b strings.Builder
	for _, j := range d.Jobs {
		if j.Kind == KindTimeout {
			b.WriteString(j.headline() + "\n")
		}
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteString(SuspectTimeoutHint + "\n")
	return headOf(b.String(), max)
}

func (d Digest) renderJobs(max int) string {
	jobs := d.Jobs
	if len(jobs) == 0 {
		return ""
	}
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
	if len(j.Seeds) > 0 {
		b.WriteString("  seeds: " + SeedFlag + strings.Join(j.Seeds, ", "+SeedFlag) + "\n")
	}
	out := headOf(b.String(), budget-1)
	if room := budget - 1 - len(out); room > 0 && len(j.Errors) > 0 {
		out += headOf("  errors:\n    "+strings.Join(j.Errors, "\n    ")+"\n", room)
	}
	if room := budget - 1 - len(out); room > 0 && len(j.Assertions) > 0 {
		out += headOf("  assertions:\n    "+strings.Join(j.Assertions, "\n    ")+"\n", room)
	}
	if room := budget - 1 - len(out); room > 0 && j.Excerpt != "" {
		out += cut(j.Excerpt, room) + "\n"
	}
	return cut(out, budget)
}
