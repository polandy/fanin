package digest

import (
	"regexp"
	"slices"
	"strings"
)

// The lines that name a failing test, its file and its assertion lines.
var (
	goAssert   = regexp.MustCompile(`^(\s+)([\w.-]+\.go):\d+: `)
	goTestFile = regexp.MustCompile(`_test\.go$`)
	pytestE    = regexp.MustCompile(`^E\s+\S`)
	phpunit    = regexp.MustCompile(`^\d+\) (\S+::\w+)`)
	phpFile    = regexp.MustCompile(`^(\S+\.php):\d+$`)
	jestTest   = regexp.MustCompile(`^\s*● (.+?)\s*$`)
	jestFile   = regexp.MustCompile(`^\s*FAIL (\S+)\s*$`)
	listEnd    = regexp.MustCompile(`^\s*(?:FAILURES!|ERRORS!|There w(?:as|ere) \d+ |(?:Test Suites|Tests|Snapshots|Time):)`)
	pwMark     = regexp.MustCompile(`^\s*✘\s+\d+\s+(?:\[[^\]]+\] › )?([^\s:]+):\d+(?::\d+)? › (.+?)(?: \(\d[\d.]*m?s\))?$`)
	pwError    = regexp.MustCompile(`^\s*Error: \S`)
	codeFrame  = regexp.MustCompile(`^\s*>?\s*\d+ \||^\s+\|`)
)

// The kinds of assertion block a group is in.
const (
	blockNone = iota
	// blockGo is a go test message: deeper indented lines continue it.
	blockGo
	// blockList is a phpunit or jest failure: it runs to the next failure or the summary.
	blockList
)

// assertions takes the failing tests, test files and assertion lines of pytest, Playwright, phpunit, jest and go
// test messages.
func (g *group) assertions(msg string) {
	switch {
	case pytestFail.MatchString(msg):
		id := pytestFail.FindStringSubmatch(msg)[1]
		g.test(id)
		g.file(strings.SplitN(id, "::", 2)[0])
	case playwright.MatchString(msg):
		m := playwright.FindStringSubmatch(msg)
		g.pwFailure(m[1], m[2])
	case pwMark.MatchString(msg):
		m := pwMark.FindStringSubmatch(msg)
		g.pwFailure(m[1], m[2])
	case g.pwWait && pwError.MatchString(msg):
		g.pwWait = false
		if g.pwCause == "" {
			g.pwCause = NormaliseError(msg)
		}
		g.open(blockList, 0, msg)
	case phpunit.MatchString(msg):
		g.test(phpunit.FindStringSubmatch(msg)[1])
		g.open(blockList, 0, msg)
	case jestTest.MatchString(msg):
		g.test(jestTest.FindStringSubmatch(msg)[1])
		g.open(blockList, 0, msg)
	case jestFile.MatchString(msg):
		g.file(jestFile.FindStringSubmatch(msg)[1])
		g.kind = blockNone
	case listEnd.MatchString(msg):
		g.kind = blockNone
	case goAssert.MatchString(msg):
		m := goAssert.FindStringSubmatch(msg)
		if goTestFile.MatchString(m[2]) && !slices.Contains(g.goFiles, m[2]) {
			g.goFiles = append(g.goFiles, m[2])
		}
		g.open(blockGo, len(m[1]), msg)
	case pytestE.MatchString(msg):
		g.open(blockNone, 0, msg)
	case g.kind == blockList:
		if m := phpFile.FindStringSubmatch(strings.TrimSpace(msg)); m != nil {
			g.file(m[1])
		}
		if !codeFrame.MatchString(msg) {
			g.assert(msg)
		}
	}
}

// pwFailure takes a Playwright failure header: the test, its spec file, and the Error line that follows it.
func (g *group) pwFailure(file, name string) {
	g.test(file + " › " + name)
	g.file(file)
	g.pwWait = true
}

// goContinued takes a deeper indented line of the go test message before it.
func (g *group) goContinued(msg string) bool {
	if g.kind != blockGo {
		return false
	}
	if len(msg)-len(strings.TrimLeft(msg, " \t")) > g.indent && strings.TrimSpace(msg) != "" {
		g.assert(msg)
		return true
	}
	g.kind = blockNone
	return false
}

// open starts an assertion block of kind with its first line.
func (g *group) open(kind, indent int, first string) {
	g.kind, g.indent, g.left = kind, indent, AssertBlockLines
	g.assert(first)
}

// assert keeps line as an assertion line while its block and the step have room.
func (g *group) assert(line string) {
	line = strings.TrimSpace(line)
	if line == "" || g.left <= 0 || len(g.job.Assertions) >= MaxAssertLines {
		return
	}
	g.left--
	if len(line) > MaxLine {
		line = headRunes(line, MaxLine) + "…"
	}
	g.job.Assertions = append(g.job.Assertions, line)
}

func (g *group) file(f string) {
	if !g.fileSeen[f] && len(g.job.Files) < MaxTests {
		g.fileSeen[f] = true
		g.job.Files = append(g.job.Files, f)
	}
}

func (g *group) test(id string) {
	if !g.testSeen[id] {
		g.testSeen[id] = true
		g.job.Tests = append(g.job.Tests, id)
	}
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
