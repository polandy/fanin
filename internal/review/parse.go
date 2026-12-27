package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// The review comment's contract (SCENARIOS OC-5): a header line with CommentMark and a VerdictLabel verdict after it.
const (
	CommentMark  = "PR quality review"
	VerdictLabel = "Merge readiness"
)

// FindingsFence is the info string of the fenced block that lists a review's findings as a JSON array (QL-12).
const FindingsFence = "fanin-findings"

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
	errOpenBlock = unreadableError{reason: "has a ```fanin-* block that is never closed, so no ready verdict counts"}

	labelPattern    = regexp.MustCompile(`merge[- ]?readiness`)
	notPattern      = regexp.MustCompile(`(^|[^a-z0-9])not([^a-z0-9]|$)`)
	readyPattern    = regexp.MustCompile(`(^|[^a-z0-9])ready([^a-z0-9]|$)`)
	fencePattern    = regexp.MustCompile("^\\s*```")
	headerLeadChars = " \t>#*_`"
	headerTailChars = " \t*_`"
)

// Parse returns a comment's verdict and canonical text, or ErrUnreadable when it lacks the header or a verdict. With a
// block that never closes only a not ready counts, from the block too (SCENARIOS OC-82).
func Parse(body string) (Verdict, string, error) {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	raw := strings.Split(body, "\n")
	lines, tail := withoutFindings(raw)
	header := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.ToLower(bare(l)), strings.ToLower(CommentMark)) && (i < tail || header < 0) {
			header = i
		}
	}
	// A header after text on its line goes before one in the open block, which would hide the verdict above it.
	beforeOpen := strings.Join(raw[:len(raw)-(len(lines)-tail)], "\n")
	if header < 0 || header >= tail && inlineHeader(beforeOpen) >= 0 {
		if at := inlineHeader(body); at > 0 {
			v, text, err := Parse(body[at:])
			if v == Ready && tail < len(lines) {
				return "", "", errOpenBlock
			}
			return v, text, err
		}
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
		if v == NotReady || v == Ready && i < tail {
			verdictLine, verdict = i, v
		}
	}
	switch {
	case tail < len(lines) && verdict != NotReady:
		return "", "", errOpenBlock
	case verdict == "":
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

// inlineHeader is the offset of a "## PR quality review" that follows text on its line, -1 for none.
func inlineHeader(body string) int {
	return strings.Index(strings.ToLower(body), strings.ToLower("## "+CommentMark))
}

// Preamble is the text before the review header of body, trimmed; "" when the review starts at its header.
func Preamble(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(body, "\n")
	off := 0
	for _, l := range lines {
		if strings.HasPrefix(strings.ToLower(bare(l)), strings.ToLower(CommentMark)) {
			return strings.TrimSpace(body[:off])
		}
		off += len(l) + 1
	}
	if at := inlineHeader(body); at > 0 {
		return strings.TrimSpace(body[:at])
	}
	return ""
}

// ReviewPreambleDropped is logged when a review comment had text before its header and the review starts at the header.
const ReviewPreambleDropped = "review: text before the ## " + CommentMark + " header dropped"

func logPreamble(ctx context.Context, req Request, body string) {
	if pre := Preamble(body); pre != "" {
		slog.WarnContext(ctx, ReviewPreambleDropped, "task_id", req.TaskID, "run_id", req.RunID, "pr", req.Number,
			"dropped", oneLine(pre, TextLimit))
	}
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

var fenceOpen = regexp.MustCompile("^\\s*```" + FindingsFence + "\\s*$")

// ParseFindings returns the findings of a review comment's one FindingsFence block; `[]` is a review without
// findings. A missing, repeated, unclosed or malformed block is ErrUnreadable, never an empty list (QL-13).
func ParseFindings(body string) ([]model.Finding, error) {
	var raw []string
	open, blocks := false, 0
	for _, l := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		switch {
		case !open && fenceOpen.MatchString(l):
			open = true
			blocks++
		case open && fencePattern.MatchString(l):
			open = false
		case open:
			raw = append(raw, l)
		}
	}
	switch {
	case blocks == 0:
		return nil, unreadableError{reason: "has no ```" + FindingsFence + " block of findings"}
	case blocks > 1:
		return nil, unreadableError{reason: fmt.Sprintf("has %d ```%s blocks, want one", blocks, FindingsFence)}
	case open:
		return nil, unreadableError{reason: "has a ```" + FindingsFence + " block that is never closed"}
	}
	text := strings.Join(raw, "\n")
	if err := checkSchema(schemaFindings, FindingsFence, text); err != nil && !errors.Is(err, errNotJSON) {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.DisallowUnknownFields()
	var list []*model.Finding
	if err := dec.Decode(&list); err != nil {
		return nil, unreadableError{reason: "has a ```" + FindingsFence + " block that is no JSON list of findings: " + err.Error()}
	}
	if dec.More() {
		return nil, unreadableError{reason: "has text after the JSON list in its ```" + FindingsFence + " block"}
	}
	var out []model.Finding
	for i, f := range list {
		if f == nil {
			return nil, unreadableError{reason: fmt.Sprintf("has finding %d that is null", i)}
		}
		f.Rule = NormaliseRuleKey(f.Rule)
		if err := checkFinding(*f); err != nil {
			return nil, unreadableError{reason: fmt.Sprintf("has finding %d with %v", i, err)}
		}
		out = append(out, *f)
	}
	return out, nil
}

// checkFinding says what is wrong with f, or nil.
func checkFinding(f model.Finding) error {
	switch {
	case strings.TrimSpace(f.Path) == "":
		return fmt.Errorf("no path")
	case !slices.Contains(model.AllLayers, f.Layer):
		return fmt.Errorf("layer %q, want one of %v", f.Layer, model.AllLayers)
	case !slices.Contains(model.AllSeverities, f.Severity):
		return fmt.Errorf("severity %q, want one of %v", f.Severity, model.AllSeverities)
	case strings.ContainsAny(f.Lesson, "\r\n"):
		return fmt.Errorf("a lesson of more than one line")
	case len(f.Lesson) > model.LessonTextMax:
		return fmt.Errorf("a lesson of %d bytes, want at most %d", len(f.Lesson), model.LessonTextMax)
	}
	return nil
}

// withoutFindings drops the FindingsFence blocks from lines: the canonical text carries the prose, not the data. A
// block that never closes stays, as it may hide a not ready; tail is where it starts, len of the result without one.
func withoutFindings(lines []string) (out []string, tail int) {
	out = make([]string, 0, len(lines))
	open, from := false, 0
	for i, l := range lines {
		switch {
		case !open && (fenceOpen.MatchString(l) || blockersOpen.MatchString(l)):
			open, from = true, i
		case open && fencePattern.MatchString(l):
			open = false
		case !open:
			out = append(out, l)
		}
	}
	tail = len(out)
	if open {
		out = append(out, lines[from:]...)
	}
	return out, tail
}
