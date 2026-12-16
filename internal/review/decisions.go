package review

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// DecisionSpecHeader heads the decisions of the PR body that no spec change in the PR carries (SCENARIOS OC-52).
const DecisionSpecHeader = "Decisions without a spec change (computed by fanind, verified)"

// specDirs are the directory names whose Markdown files are spec or concept documents.
var specDirs = []string{"docs", "doc", "spec", "specs"}

// specNames are the file-name parts that make a Markdown file a spec or concept document anywhere.
var specNames = []string{"spec", "concept"}

var (
	decisionsHeadingRe = regexp.MustCompile(`(?i)^(#{1,6})\s+decisions\s*\(self\)\s*$`)
	listItemRe         = regexp.MustCompile(`^\s{0,3}(?:[-*+]|\d+[.)])\s+(.*)$`)
)

// Decisions are the list items of the body's `## Decisions (self)` section, continuation lines joined.
func Decisions(body string) []string {
	var items []string
	level := 0
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if m := anyHeadingRe.FindStringSubmatch(line); m != nil && (level == 0 || len(m[1]) <= level) {
			level = 0
			if d := decisionsHeadingRe.FindStringSubmatch(line); d != nil {
				level = len(d[1])
			}
			continue
		}
		if level == 0 {
			continue
		}
		text := strings.TrimSpace(line)
		switch m := listItemRe.FindStringSubmatch(line); {
		case m != nil:
			items = append(items, strings.TrimSpace(m[1]))
		case text != "" && len(items) > 0 && line != text:
			items[len(items)-1] += " " + text
		}
	}
	return items
}

// IsSpecDoc reports whether file is a spec or concept document: Markdown below a docs, doc, spec or specs
// directory, or Markdown whose name contains spec or concept.
func IsSpecDoc(file string) bool {
	if !strings.EqualFold(path.Ext(file), ".md") {
		return false
	}
	name := strings.ToLower(path.Base(file))
	for _, n := range specNames {
		if strings.Contains(name, n) {
			return true
		}
	}
	dirs := strings.Split(strings.ToLower(path.Dir(file)), "/")
	for _, d := range specDirs {
		if slices.Contains(dirs, d) {
			return true
		}
	}
	return false
}

// sameSpecRe marks a decision that continues the previous one: it says "same spec" or "same section".
var sameSpecRe = regexp.MustCompile(`(?i)\bsame\s+(?:spec|section|doc|document)\b`)

// undocumented are the decisions that link no spec or concept document the PR changes; a decision that says "same
// spec" or "same section" right after one that links a changed document counts as linked to it.
func undocumented(decisions, files []string) []string {
	var specs []string
	for _, f := range files {
		if IsSpecDoc(f) {
			specs = append(specs, f)
		}
	}
	var out []string
	linked := false
	for _, d := range decisions {
		switch {
		case slices.ContainsFunc(specs, func(s string) bool { return strings.Contains(d, s) }):
			linked = true
		case linked && sameSpecRe.MatchString(d):
		default:
			linked = false
			out = append(out, d)
		}
	}
	return out
}

// writeDecisionSpecs adds the PR body's decisions that link no changed spec document and returns them; a body
// without decisions reads nothing, an unreadable file list is an error.
func (r *Reviewer) writeDecisionSpecs(ctx context.Context, b *strings.Builder, req Request, body string) ([]string,
	error) {
	decisions := Decisions(body)
	if len(decisions) == 0 {
		return nil, nil
	}
	files, err := r.forge.Files(ctx, req.Repo, req.Number)
	if err != nil {
		return nil, fmt.Errorf("review: read the files of %s#%d for the decision spec check: %w", req.Repo,
			req.Number, err)
	}
	missing := undocumented(decisions, files)
	if len(missing) == 0 {
		return nil, nil
	}
	fmt.Fprintf(b, "\n## %s\n\nThese decisions of the PR's Decisions (self) section link no spec or concept "+
		"document this PR changes:\n", DecisionSpecHeader)
	for _, d := range missing {
		fmt.Fprintf(b, "- %s\n", oneLine(d, TextLimit))
	}
	b.WriteString("Each decision a worker or the owner took belongs in the spec or concept document of the affected " +
		"feature, changed in the same PR, and the section links it. Name them in the verdict comment as a blocker " +
		"and mark the PR not ready. Fanind computed this list; do not recompute it. For the decisions not listed, " +
		"check that the linked spec change really states the chosen behaviour. A decision whose only link is a spec " +
		"section the PR does not change, saying the spec already states it, stays a blocker: the worker moves it out " +
		"of Decisions (self) as a note.\n")
	return missing, nil
}

// decisionBlockerID is the stable ID of the blocker fanind raises for decisions without a spec change.
const decisionBlockerID = "fanind-decision-spec"

// unspecified turns a ready verdict into not ready while decisions lack their spec change: it returns the verdict
// and the blockers with fanind's own must-fix blocker, which replaces an earlier one of the same ID.
func unspecified(verdict Verdict, blockers []model.Blocker, missing []string) (Verdict, []model.Blocker) {
	if verdict != Ready || len(missing) == 0 {
		return verdict, blockers
	}
	blockers = slices.DeleteFunc(slices.Clone(blockers), func(b model.Blocker) bool { return b.ID == decisionBlockerID })
	return NotReady, append(blockers, model.Blocker{
		ID:    decisionBlockerID,
		Class: model.BlockerMustFix,
		Summary: fmt.Sprintf("%d decisions without a spec change in this PR: %s", len(missing),
			oneLine(strings.Join(missing, "; "), TextLimit)),
		Evidence: "the PR body's Decisions (self) section links no spec or concept document this PR changes",
		Acceptance: "each decision links a spec or concept document the PR changes, or a non-decision note moves " +
			"out of Decisions (self)",
		Status: model.BlockerOpen,
	})
}

// blockerLine is a fanind blocker as the worker reads it: ID, class, summary, evidence and acceptance, verbatim.
func blockerLine(b model.Blocker) string {
	return fmt.Sprintf("%s (%s): %s. Evidence: %s. Done when: %s", b.ID, b.Class, b.Summary, b.Evidence, b.Acceptance)
}

// BlockerComment is the follow-up comment that carries fanind's own blocker; it reads as a not-ready review, so the
// worker's nudge and the owner see it as the newest review comment (SCENARIOS OC-52).
func BlockerComment(b model.Blocker, missing []string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "## %s: fanind blocker\n\nfanind turned a ready review into not ready.\n\n### Blockers\n\n", CommentMark)
	fmt.Fprintf(&sb, "- `%s` (%s): %s\n  - Evidence: %s\n  - Done when: %s\n", b.ID, b.Class, b.Summary, b.Evidence,
		b.Acceptance)
	if len(missing) > 0 {
		sb.WriteString("\nDecisions without a spec change:\n")
		for _, d := range missing {
			fmt.Fprintf(&sb, "- %s\n", oneLine(d, TextLimit))
		}
	}
	fmt.Fprintf(&sb, "\n%s: %s\n", VerdictLabel, NotReady)
	return sb.String()
}
