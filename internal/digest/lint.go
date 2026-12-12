package digest

import (
	"fmt"
	"regexp"
	"strings"
)

// DefaultLintLines is fix_lint_lines when the config does not set it.
const DefaultLintLines = 60

var (
	lintJob   = regexp.MustCompile(`(?i)lint|vet|static|check|analy`)
	finding   = regexp.MustCompile(`^\S+\.\w+:\d+(?::\d+)?:? +(\S.*)$`)
	trailRule = regexp.MustCompile(`\s+[(\[]([\w./-]+)[)\]]$`)
	leadRule  = regexp.MustCompile(`^([A-Z]+\d+)\b`)
)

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
