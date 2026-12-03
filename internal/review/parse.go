package review

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// The review comment's contract (SCENARIOS OC-5): a header line with CommentMark and a VerdictLabel verdict after it.
const (
	CommentMark  = "PR quality review"
	VerdictLabel = "Merge readiness"
)

// Verdict is the merge readiness a review gives.
type Verdict string

// The verdicts.
const (
	Ready    Verdict = "Ready"
	NotReady Verdict = "Not ready"
)

// unreadableError says why a review comment has no verdict; it matches ErrUnreadable.
type unreadableError struct{ reason string }

func (e unreadableError) Error() string { return "review: unreadable review: it " + e.reason }
func (e unreadableError) Unwrap() error { return ErrUnreadable }

var (
	errNoHeader  = unreadableError{reason: "does not start with ## " + CommentMark}
	errNoVerdict = unreadableError{reason: "has no merge readiness verdict after the header"}

	labelPattern    = regexp.MustCompile(`merge[- ]?readiness`)
	notPattern      = regexp.MustCompile(`(^|[^a-z0-9])not([^a-z0-9]|$)`)
	readyPattern    = regexp.MustCompile(`(^|[^a-z0-9])ready([^a-z0-9]|$)`)
	fencePattern    = regexp.MustCompile("^\\s*```")
	headerLeadChars = " \t>#*_`"
	headerTailChars = " \t*_`"
)

// Parse returns a comment's verdict and canonical text, or ErrUnreadable when it lacks the header or a verdict.
func Parse(body string) (Verdict, string, error) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	header := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.ToLower(bare(l)), strings.ToLower(CommentMark)) {
			header = i
		}
	}
	if header < 0 {
		return "", "", errNoHeader
	}
	verdictLine, verdict := -1, Verdict("")
	for i := header + 1; i < len(lines); i++ {
		lower := strings.ToLower(lines[i])
		loc := labelPattern.FindStringIndex(lower)
		if loc == nil {
			continue
		}
		v := verdictOf(lower[loc[1]:])
		for j := i + 1; v == "" && j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) != "" {
				v = verdictOf(strings.ToLower(lines[j]))
				break
			}
		}
		if v != "" {
			verdictLine, verdict = i, v
		}
	}
	if verdict == "" {
		return "", "", errNoVerdict
	}
	rest := strings.TrimRight(bare(lines[header])[len(CommentMark):], headerTailChars)
	out := []string{"## " + CommentMark + rest}
	last := verdictLine - 1
	for last > header && (strings.TrimSpace(lines[last]) == "" || fencePattern.MatchString(lines[last])) {
		last--
	}
	for _, l := range lines[header+1 : last+1] {
		if !fencePattern.MatchString(l) {
			out = append(out, l)
		}
	}
	out = append(out, "", VerdictLabel+": "+string(verdict))
	return verdict, strings.Join(out, "\n"), nil
}

func bare(s string) string { return strings.TrimLeft(s, headerLeadChars) }

func verdictOf(lower string) Verdict {
	switch {
	case notPattern.MatchString(lower):
		return NotReady
	case readyPattern.MatchString(lower):
		return Ready
	}
	return ""
}

// LatestText returns the canonical text of the newest comment that parses as a review, whole: the Blockers section
// leads, then the Findings, then the rest and the verdict line.
func LatestText(comments []forge.Comment) (string, error) {
	for i := len(comments) - 1; i >= 0; i-- {
		if _, text, err := Parse(comments[i].Body); err == nil {
			return blockersFirst(text), nil
		}
	}
	return "", fmt.Errorf("%w: none of %d comments has the ## %s header and a verdict; the nudge uses the gate's reasons",
		ErrUnreadable, len(comments), CommentMark)
}

// OpenBlockers returns the Blockers section of a review text on one line, cut to TextLimit characters, or "" when it has none.
func OpenBlockers(text string) string {
	_, secs := sections(text)
	for _, s := range secs {
		if s.kind != blockersKind {
			continue
		}
		head := sectionHead.FindString(s.lines[0])
		body := oneLine(strings.Join(append([]string{s.lines[0][len(head):]}, s.lines[1:]...), "\n"), TextLimit)
		body = strings.TrimLeft(body, ":*_ \t-")
		if strings.EqualFold(strings.Trim(body, "*_. "), "none") {
			return ""
		}
		return body
	}
	return ""
}

const (
	blockersKind = "blockers"
	findingsKind = "findings"
)

var (
	sectionHead = regexp.MustCompile(`(?i)^[\s#>*_\d.\-]*(blockers|findings)\b`)
	anyHead     = regexp.MustCompile(`^\s*(#+\s|(\d+\.\s*)?\*\*[^*]+\*\*)`)
)

type section struct {
	kind  string
	lines []string
}

// sections splits text into the lines before the first section heading and the sections; only Blockers and Findings
// have a kind.
func sections(text string) ([]string, []section) {
	var pre []string
	var secs []section
	for _, l := range strings.Split(text, "\n") {
		if m := sectionHead.FindStringSubmatch(l); m != nil && anyHead.MatchString(l) {
			secs = append(secs, section{kind: strings.ToLower(m[1]), lines: []string{l}})
			continue
		}
		if n := len(secs); n > 0 && secs[n-1].kind != "" && depth(l) > depth(secs[n-1].lines[0]) {
			secs[n-1].lines = append(secs[n-1].lines, l)
			continue
		}
		switch {
		case len(secs) == 0 && !anyHead.MatchString(l) || len(pre) == 0 && len(secs) == 0:
			pre = append(pre, l)
		case anyHead.MatchString(l) || strings.HasPrefix(l, VerdictLabel+":"):
			secs = append(secs, section{lines: []string{l}})
		default:
			last := &secs[len(secs)-1]
			last.lines = append(last.lines, l)
		}
	}
	return pre, secs
}

// depth is the number of leading # of a markdown heading line, 0 for any other line.
func depth(l string) int {
	t := strings.TrimSpace(l)
	return len(t) - len(strings.TrimLeft(t, "#"))
}

// blockersFirst moves the Blockers section, then the Findings, ahead of the other sections; the title stays first.
func blockersFirst(text string) string {
	pre, secs := sections(text)
	out := append([]string{}, pre...)
	for _, kind := range []string{blockersKind, findingsKind} {
		for _, s := range secs {
			if s.kind == kind {
				out = append(out, s.lines...)
			}
		}
	}
	for _, s := range secs {
		if s.kind == "" {
			out = append(out, s.lines...)
		}
	}
	return strings.Join(out, "\n")
}

// oneLine collapses whitespace and cuts s to limit characters; limit 0 keeps all of it.
func oneLine(s string, limit int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if limit > 0 && len(r) > limit {
		r = r[:limit]
	}
	return string(r)
}
