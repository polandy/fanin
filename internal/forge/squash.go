package forge

import (
	"fmt"
	"regexp"
	"strings"
)

// SummaryMaxLines is the most lines of a PR body the squash body keeps (see SCENARIOS MG-6).
const SummaryMaxLines = 12

// CommitTypes are the Conventional Commit types a squash subject may start with.
var CommitTypes = []string{"feat", "fix", "docs", "chore", "refactor", "test", "ci"}

var (
	titleRe     = regexp.MustCompile(`^(` + strings.Join(CommitTypes, "|") + `)(\([^)]+\))?!?: \S`)
	headingRe   = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*$`)
	checklistRe = regexp.MustCompile(`^\s*[-*+]\s+\[[ xX]\]`)
	commentRe   = regexp.MustCompile(`(?s)<!--.*?-->\n?`)
	trailerRe   = regexp.MustCompile(`^([A-Za-z0-9-]+): (\S.*)$`)
	// skipSections are the headings whose sections hold test or setup steps, not what the change does.
	skipSections = regexp.MustCompile(`(?i)^(test plan|testing|tests|how to test|setup|checklist|verification|screenshots)\b`)
	// attributionRe are the generator and co-author lines a squash never carries.
	attributionRe = regexp.MustCompile(`(?i)^(🤖 generated with|co-authored-by:)`)
)

// Trailer is one "Key: Value" line of a squash body.
type Trailer struct {
	Key   string
	Value string
}

// ConventionalTitle reports whether title is "<type>[(scope)][!]: <subject>" with a type of CommitTypes.
func ConventionalTitle(title string) bool { return titleRe.MatchString(title) }

// ParseTrailer reads one "Key: Value" line; anything else is ErrInvalidRequest.
func ParseTrailer(line string) (Trailer, error) {
	m := trailerRe.FindStringSubmatch(line)
	if m == nil {
		return Trailer{}, fmt.Errorf("%w: trailer %q; write it as one line \"Key: Value\" with a key of letters, digits and dashes",
			ErrInvalidRequest, line)
	}
	return Trailer{Key: m[1], Value: m[2]}, nil
}

// SquashSubject is the squash subject: the PR title followed by " (#n)" (see SCENARIOS MG-6).
func SquashSubject(title string, number int) string { return fmt.Sprintf("%s (#%d)", title, number) }

// SquashSummary is the part of a PR body a squash body keeps: its prose without headings, checklists, code blocks,
// HTML comments, attribution lines and test or setup sections, cut at SummaryMaxLines (see SCENARIOS MG-6).
func SquashSummary(body string) string {
	body = commentRe.ReplaceAllString(strings.ReplaceAll(body, "\r\n", "\n"), "")
	var kept []string
	skip, fence := false, false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil {
			skip = skipSections.MatchString(m[1])
			continue
		}
		if skip || checklistRe.MatchString(line) || attributionRe.MatchString(line) {
			continue
		}
		if line == "" && (len(kept) == 0 || kept[len(kept)-1] == "") {
			continue
		}
		kept = append(kept, line)
	}
	kept = kept[:min(len(kept), SummaryMaxLines)]
	return strings.TrimRight(strings.Join(kept, "\n"), "\n")
}

// NewSquash builds the squash merge of pr: subject from SquashSubject, body of the SquashSummary of the PR body
// followed by the trailers, bound to the PR's head. A PR without a Conventional Commit title, head branch or head
// SHA is ErrInvalidRequest, so a bad view never reaches the merge.
func NewSquash(pr PR, trailers []Trailer) (MergeRequest, error) {
	switch {
	case pr.Repo == "" || pr.Number <= 0:
		return MergeRequest{}, fmt.Errorf("%w: PR repo %q number %d; read the PR from the forge first", ErrInvalidRequest, pr.Repo, pr.Number)
	case strings.TrimSpace(pr.Title) == "":
		return MergeRequest{}, fmt.Errorf("%w: PR %s#%d has an empty title; give the PR a title", ErrInvalidRequest, pr.Repo, pr.Number)
	case !ConventionalTitle(pr.Title):
		return MergeRequest{}, fmt.Errorf("%w: PR %s#%d title %q has no Conventional Commit type; retitle it as "+
			"\"<type>(scope): subject\" with a type of %s", ErrInvalidRequest, pr.Repo, pr.Number, pr.Title,
			strings.Join(CommitTypes, "|"))
	case pr.HeadBranch == "" || pr.HeadSHA == "":
		return MergeRequest{}, fmt.Errorf("%w: PR %s#%d has head branch %q sha %q; re-read the PR", ErrInvalidRequest, pr.Repo, pr.Number, pr.HeadBranch, pr.HeadSHA)
	}
	lines := make([]string, 0, len(trailers))
	for _, t := range trailers {
		if t.Key == "" || strings.ContainsAny(t.Key, ": \n") || strings.Contains(t.Value, "\n") {
			return MergeRequest{}, fmt.Errorf("%w: trailer %q: %q; use one line \"Key: Value\" with a key without spaces or colons", ErrInvalidRequest, t.Key, t.Value)
		}
		lines = append(lines, t.Key+": "+t.Value)
	}
	parts := make([]string, 0, 2)
	if summary := SquashSummary(pr.Body); summary != "" {
		parts = append(parts, summary)
	}
	if len(lines) > 0 {
		parts = append(parts, strings.Join(lines, "\n"))
	}
	return MergeRequest{
		Repo:    pr.Repo,
		Number:  pr.Number,
		Subject: SquashSubject(pr.Title, pr.Number),
		Body:    strings.Join(parts, "\n\n"),
		HeadSHA: pr.HeadSHA,
	}, nil
}
