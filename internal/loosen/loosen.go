// Package loosen decides from a unified diff whether a change to a guarded file loosens a quality check (SCENARIOS
// QL-6). The decision is deterministic and fails closed: a changed line it cannot place as a tightening counts as a
// loosening.
package loosen

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/pathglob"
)

// Kind says how a changed line loosens a check.
type Kind string

// The kinds of loosening.
const (
	// BaselineUp is a number that moved the loose way: a limit up or a floor such as coverage down.
	BaselineUp Kind = "baseline up"
	// RuleDisabled is a rule switched off or removed.
	RuleDisabled Kind = "rule disabled"
	// ExceptionAdded is an exclusion, ignore, nolint or failure-tolerating line added.
	ExceptionAdded Kind = "exception added"
	// StepRemoved is a check step or recipe line removed.
	StepRemoved Kind = "check step removed"
	// Ambiguous is a change the detector cannot place as a tightening.
	Ambiguous Kind = "ambiguous change"
)

// noPatch is the line of a finding for a file whose diff the forge did not give (binary or too large).
const noPatch = "no diff available"

// Finding is one loosening line of a guarded file.
type Finding struct {
	File string
	Kind Kind
	// Line is the changed line, trimmed.
	Line string
}

// Patch is the unified-diff body of one changed file; an empty Patch is a file the forge gave no diff for.
type Patch struct {
	File  string
	Patch string
}

var (
	numberRe     = regexp.MustCompile(`\d+(?:\.\d+)?`)
	floorRe      = regexp.MustCompile(`(?i)min|cover|floor|fail[_-]?under`)
	disabledRe   = regexp.MustCompile(`(?i)disable|enabled?"?\s*[:=]\s*(?:false|off|no|0)\b|"off"|:\s*off\b`)
	exceptionRe  = regexp.MustCompile(`(?i)nolint|noqa|ignore|exclu|skip|allow|whitelist|exempt|baseline|\|\|\s*true|continue-on-error|exit 0`)
	enableRe     = regexp.MustCompile(`(?i)enable|severity|strict|fail`)
	stepRe       = regexp.MustCompile(`^\s*(?:-\s+(?:run|name|uses):|(?:run|uses):)|^\t`)
	tightenAddRe = regexp.MustCompile(`(?i)enabled?"?\s*[:=]\s*true\b|^\s*-\s+(?:run|name|uses):`)
)

// Guarded returns the loosening findings of the patches whose file matches a guard glob, in input order. A guarded
// file without a patch is ambiguous.
func Guarded(guard []string, patches []Patch) []Finding {
	var out []Finding
	for _, p := range patches {
		if !onGuard(guard, p.File) {
			continue
		}
		if p.Patch == "" {
			out = append(out, Finding{File: p.File, Kind: Ambiguous, Line: noPatch})
			continue
		}
		out = append(out, Diff(p.File, p.Patch)...)
	}
	return out
}

func onGuard(guard []string, file string) bool {
	for _, g := range guard {
		if pathglob.Match(g, file) {
			return true
		}
	}
	return false
}

// Diff returns the loosening findings of one file's patch; a patch that only tightens has none.
func Diff(file, patch string) []Finding {
	var out []Finding
	var removed, added []string
	flush := func() {
		out = append(out, block(file, removed, added)...)
		removed, added = nil, nil
	}
	for line := range strings.Lines(patch) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "-"):
			if len(added) > 0 {
				flush()
			}
			removed = append(removed, line[1:])
		case strings.HasPrefix(line, "+"):
			added = append(added, line[1:])
		default:
			flush()
		}
	}
	flush()
	return out
}

// block judges one run of removed then added lines: numbers of the same shape pair up, the rest is judged alone.
func block(file string, removed, added []string) []Finding {
	var out []Finding
	used := make([]bool, len(added))
	paired := make([]bool, len(removed))
	for i, r := range removed {
		skel, ok := skeleton(r)
		if !ok {
			continue
		}
		for j, a := range added {
			if used[j] {
				continue
			}
			if s, ok := skeleton(a); ok && s == skel {
				used[j], paired[i] = true, true
				if numbersLoosen(r, a) {
					out = append(out, Finding{File: file, Kind: BaselineUp, Line: strings.TrimSpace(a)})
				}
				break
			}
		}
	}
	for i, r := range removed {
		if !paired[i] {
			out = append(out, judgeRemoved(file, r)...)
		}
	}
	for j, a := range added {
		if !used[j] {
			out = append(out, judgeAdded(file, a)...)
		}
	}
	return out
}

// skeleton is line with its numbers masked; ok is false when it has none.
func skeleton(line string) (string, bool) {
	if !numberRe.MatchString(line) {
		return "", false
	}
	return strings.TrimSpace(numberRe.ReplaceAllString(line, "#")), true
}

// numbersLoosen reports whether a number of next moved the loose way from prev: up, or down for a floor.
func numbersLoosen(prev, next string) bool {
	floor := floorRe.MatchString(prev)
	p, n := numberRe.FindAllString(prev, -1), numberRe.FindAllString(next, -1)
	for i := range p {
		a, errA := strconv.ParseFloat(p[i], 64)
		b, errB := strconv.ParseFloat(n[i], 64)
		if errA != nil || errB != nil || (floor && b < a) || (!floor && b > a) {
			return true
		}
	}
	return false
}

func judgeAdded(file, line string) []Finding {
	t := strings.TrimSpace(line)
	switch {
	case t == "" || neutral(file, t):
		return nil
	case disabledRe.MatchString(line):
		return []Finding{{File: file, Kind: RuleDisabled, Line: t}}
	case exceptionRe.MatchString(line):
		return []Finding{{File: file, Kind: ExceptionAdded, Line: t}}
	case tightenAddRe.MatchString(line) && !isProse(file):
		return nil
	}
	return []Finding{{File: file, Kind: Ambiguous, Line: t}}
}

func judgeRemoved(file, line string) []Finding {
	t := strings.TrimSpace(line)
	switch {
	case t == "" || neutral(file, t):
		return nil
	case (exceptionRe.MatchString(line) || disabledRe.MatchString(line)) && !isProse(file):
		return nil
	case enableRe.MatchString(line):
		return []Finding{{File: file, Kind: RuleDisabled, Line: t}}
	case stepRe.MatchString(line):
		return []Finding{{File: file, Kind: StepRemoved, Line: t}}
	}
	return []Finding{{File: file, Kind: Ambiguous, Line: t}}
}

// slashCode are the extensions whose // lines run or are data instead of a comment, "" for a Makefile or a script.
var slashCode = []string{"", ".sh", ".bash", ".mk", ".py", ".yml", ".yaml", ".toml"}

// neutral reports whether the changed line t of file is a comment, so it can loosen nothing (SCENARIOS QL-58).
func neutral(file, t string) bool {
	switch {
	case isProse(file) || strings.HasPrefix(t, "#!"):
		return false
	case strings.HasPrefix(t, "//"):
		return !slices.Contains(slashCode, path.Ext(file))
	}
	return isComment(t)
}

// isProse reports whether file is Markdown: a heading or a rule that names a word such as skip is an instruction.
func isProse(file string) bool { return path.Ext(file) == ".md" }

func isComment(t string) bool { return strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") }

// Ratchet returns the loosening findings of a shared path's patch under the strict rule (SCENARIOS SC-34, SC-35): a
// removed line tightens unless it holds a floor, a changed number line tightens only when it pairs with the same line
// whose numbers stay or move the strict way, and any other added line loosens. A missing patch is ambiguous.
func Ratchet(file, patch string) []Finding {
	if patch == "" {
		return []Finding{{File: file, Kind: Ambiguous, Line: noPatch}}
	}
	var out []Finding
	var removed, added []string
	flush := func() {
		out = append(out, ratchetBlock(file, removed, added)...)
		removed, added = nil, nil
	}
	for line := range strings.Lines(patch) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "-"):
			if len(added) > 0 {
				flush()
			}
			removed = append(removed, line[1:])
		case strings.HasPrefix(line, "+"):
			added = append(added, line[1:])
		default:
			flush()
		}
	}
	flush()
	return out
}

// ratchetBlock judges one run of removed then added lines of a shared path.
func ratchetBlock(file string, removed, added []string) []Finding {
	var out []Finding
	used := make([]bool, len(added))
	for _, r := range removed {
		j := pairOf(r, added, used)
		switch {
		case j >= 0 && numbersLoosen(r, added[j]):
			out = append(out, Finding{File: file, Kind: BaselineUp, Line: strings.TrimSpace(added[j])})
		case j < 0 && floorRe.MatchString(r):
			out = append(out, Finding{File: file, Kind: RuleDisabled, Line: strings.TrimSpace(r)})
		}
	}
	for j, a := range added {
		if t := strings.TrimSpace(a); !used[j] && t != "" && !isComment(t) {
			out = append(out, Finding{File: file, Kind: ExceptionAdded, Line: t})
		}
	}
	return out
}

// pairOf marks and returns the first unused added line with the numbered skeleton of r, or -1.
func pairOf(r string, added []string, used []bool) int {
	skel, ok := skeleton(r)
	if !ok {
		return -1
	}
	for j, a := range added {
		if s, ok := skeleton(a); ok && !used[j] && s == skel {
			used[j] = true
			return j
		}
	}
	return -1
}
