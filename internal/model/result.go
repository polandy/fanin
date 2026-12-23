package model

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// FieldCap is the most characters a free-text result field keeps (see SCENARIOS AW-2).
const FieldCap = 400

// HoldReasonCap is the most characters a hold reason keeps: room for a verify run's refused calls (SCENARIOS VF-48).
const HoldReasonCap = 2000

// MaxWidenPaths is the most widen_paths a blocked result carries (see SCENARIOS SC-9).
const MaxWidenPaths = 20

// ErrInvalidResult is returned for a worker result that lacks the field its kind needs.
var ErrInvalidResult = errors.New("model: invalid worker result")

// ResultKind is the outcome a worker reports through fanin_report.
type ResultKind string

// The result kinds; the bash statuses DONE PR, PUSHED, COMMITTED, ISSUE, NOTHING and BLOCKED.
const (
	ResultDonePR    ResultKind = "done_pr"
	ResultPushed    ResultKind = "pushed"
	ResultCommitted ResultKind = "committed"
	ResultIssue     ResultKind = "issue"
	ResultNothing   ResultKind = "nothing"
	ResultBlocked   ResultKind = "blocked"
	// ResultFile is an analysis's answer: a browser-viewable file fanind stores and serves under the task.
	ResultFile ResultKind = "file"
)

// AllResultKinds lists every ResultKind.
var AllResultKinds = []ResultKind{
	ResultDonePR, ResultPushed, ResultCommitted, ResultIssue, ResultNothing, ResultBlocked, ResultFile,
}

// ParseResultKind reads a reported result kind; an unknown value is ErrUnknownValue.
func ParseResultKind(s string) (ResultKind, error) { return parse("result kind", s, AllResultKinds) }

// BlockedReason is the class a blocked result names; fanind decides what follows (see SCENARIOS BR-1).
type BlockedReason string

// The blocked reasons.
const (
	// ReasonVerifyRedOutsideDiff is a check that is red for a cause outside the worker's diff; Test names it.
	ReasonVerifyRedOutsideDiff BlockedReason = "verify_red_outside_diff"
	// ReasonNeedsSecret is a credential or secret only the owner can provide.
	ReasonNeedsSecret BlockedReason = "needs_secret"
	// ReasonNeedsDecision is a design, product or scope question for the owner.
	ReasonNeedsDecision BlockedReason = "needs_decision"
	// ReasonEnvBroken is a worker environment that cannot build or test, such as a missing tool.
	ReasonEnvBroken BlockedReason = "env_broken"
)

// AllBlockedReasons lists every BlockedReason.
var AllBlockedReasons = []BlockedReason{
	ReasonVerifyRedOutsideDiff, ReasonNeedsSecret, ReasonNeedsDecision, ReasonEnvBroken,
}

// ParseBlockedReason reads a reported blocked reason; an unknown value is ErrUnknownValue.
func ParseBlockedReason(s string) (BlockedReason, error) {
	return parse("blocked reason", s, AllBlockedReasons)
}

// lineSuffix is a trailing ":<line>" of a test path.
var lineSuffix = regexp.MustCompile(`:[0-9]+$`)

// SuspectKey is the test a suspect-test report names, without a trailing line number.
func SuspectKey(test string) string { return lineSuffix.ReplaceAllString(strings.TrimSpace(test), "") }

// Result is a worker's structured report.
type Result struct {
	Kind ResultKind
	// PR is the pull request number of done_pr.
	PR int
	// Branch is the branch of pushed and committed.
	Branch string
	// Issue is the issue number of issue.
	Issue int
	// IssueURL is the optional web address of Issue.
	IssueURL string
	// File is the name of the result file of kind file; its extension says html or markdown.
	File string `json:",omitempty"`
	// Content is the body of File; fanind stores it apart from the run's result, so it is never serialised.
	Content string `json:"-"`
	// Attachments are the files of a PR report; fanind stores them apart from the run's result.
	Attachments []Attachment `json:"-"`
	// Text is the reason of nothing, the question of blocked, or a note on any kind.
	Text string
	// Reason is the class of blocked.
	Reason BlockedReason `json:",omitempty"`
	// Test is the repo path of the red test of verify_red_outside_diff, or of a needs_decision about a red test.
	Test string `json:",omitempty"`
	// WidenPaths are the files outside allowed_paths a push was refused on; blocked only (SCENARIOS SC-9).
	WidenPaths []string `json:",omitempty"`
}

// Normalize returns r with Branch and Text cut to one line of at most FieldCap characters.
func (r Result) Normalize() Result {
	r.Branch = CapField(r.Branch)
	r.Text = CapField(r.Text)
	r.Test = CapField(r.Test)
	r.IssueURL = strings.TrimSpace(r.IssueURL)
	r.File = CapField(r.File)
	var paths []string
	for _, p := range r.WidenPaths {
		if p = CapField(p); p != "" {
			paths = append(paths, p)
		}
	}
	r.WidenPaths = paths
	return r
}

// Same reports whether r and o carry the same fields.
func (r Result) Same(o Result) bool {
	return r.Kind == o.Kind && r.PR == o.PR && r.Branch == o.Branch && r.Issue == o.Issue &&
		r.IssueURL == o.IssueURL && r.File == o.File && r.Text == o.Text && r.Reason == o.Reason && r.Test == o.Test &&
		slices.Equal(r.WidenPaths, o.WidenPaths)
}

// Validate checks that r carries the field its kind needs.
func (r Result) Validate() error {
	var missing string
	switch r.Kind {
	case ResultDonePR:
		if r.PR <= 0 {
			missing = "a PR number above 0"
		}
	case ResultPushed, ResultCommitted:
		if strings.TrimSpace(r.Branch) == "" {
			missing = "a branch"
		}
	case ResultIssue:
		if r.Issue <= 0 {
			missing = "an issue number above 0"
		}
	case ResultFile:
		if _, err := ParseFileFormat(r.File); err != nil {
			return fmt.Errorf("%w: kind %q: %w", ErrInvalidResult, r.Kind, err)
		}
		if len(r.Content) > MaxResultFileBytes {
			return fmt.Errorf("%w: kind %q: file %q is %d bytes, over %d; shorten the report",
				ErrInvalidResult, r.Kind, r.File, len(r.Content), MaxResultFileBytes)
		}
	case ResultNothing, ResultBlocked:
		if strings.TrimSpace(r.Text) == "" {
			missing = "a text"
		}
	default:
		return fmt.Errorf("%w: kind %q; use one of %v", ErrInvalidResult, r.Kind, AllResultKinds)
	}
	if missing != "" {
		return fmt.Errorf("%w: kind %q needs %s", ErrInvalidResult, r.Kind, missing)
	}
	if err := r.validReason(); err != nil {
		return err
	}
	if err := validAttachments(r.Kind, r.Attachments); err != nil {
		return err
	}
	return validIssueURL(r.IssueURL)
}

// validReason checks that blocked names a known reason, verify_red_outside_diff its test, and no other kind either;
// widen paths ride on blocked only.
func (r Result) validReason() error {
	if r.Kind != ResultFile && (r.File != "" || r.Content != "") {
		return fmt.Errorf("%w: kind %q takes no file or content; send them only with %s", ErrInvalidResult, r.Kind,
			ResultFile)
	}
	if r.Kind != ResultBlocked {
		if r.Reason != "" || r.Test != "" || len(r.WidenPaths) > 0 {
			return fmt.Errorf("%w: kind %q takes no reason, test or widen paths; send them only with %s",
				ErrInvalidResult, r.Kind, ResultBlocked)
		}
		return nil
	}
	if len(r.WidenPaths) > MaxWidenPaths {
		return fmt.Errorf("%w: %d widen paths; send at most %d", ErrInvalidResult, len(r.WidenPaths), MaxWidenPaths)
	}
	if _, err := ParseBlockedReason(string(r.Reason)); err != nil {
		return fmt.Errorf("%w: %s needs a reason: %w", ErrInvalidResult, ResultBlocked, err)
	}
	hasTest := strings.TrimSpace(r.Test) != ""
	switch {
	case r.Reason == ReasonVerifyRedOutsideDiff && !hasTest:
		return fmt.Errorf("%w: reason %s needs the red test's repo path in test", ErrInvalidResult, r.Reason)
	case r.Reason != ReasonVerifyRedOutsideDiff && r.Reason != ReasonNeedsDecision && hasTest:
		return fmt.Errorf("%w: reason %s takes no test; send test only with %s or %s", ErrInvalidResult, r.Reason,
			ReasonVerifyRedOutsideDiff, ReasonNeedsDecision)
	}
	return nil
}

// validIssueURL accepts an empty URL or an absolute http(s) URL of at most FieldCap characters; a URL is never cut.
func validIssueURL(s string) error {
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len([]rune(s)) > FieldCap ||
		strings.ContainsAny(s, " \t\r\n") {
		return fmt.Errorf("%w: issue URL %q; send an absolute http(s) URL of at most %d characters or none",
			ErrInvalidResult, s, FieldCap)
	}
	return nil
}

// CapField joins every whitespace run of s into one space, trims it and cuts it to FieldCap characters.
func CapField(s string) string { return CapText(s, FieldCap) }

// CapText joins every whitespace run of s into one space, trims it and cuts it to n characters.
func CapText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}
