package review

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
)

// DecisionSpecHeader heads the decisions of the PR body that no spec change in the PR carries (SCENARIOS OC-52).
const DecisionSpecHeader = "Decisions without a spec change (computed by fanind, verified)"

// specDirs are the directory names whose Markdown files are spec or concept documents.
var specDirs = []string{"docs", "doc", "spec", "specs"}

// specNames are the file-name parts that make a Markdown file a spec, concept or requirements document anywhere.
var specNames = []string{"spec", "concept", "requirements"}

// noSpecImpactRe marks a decision that changes nothing a spec states: "no spec impact: <reason>" (SCENARIOS OC-68).
var noSpecImpactRe = regexp.MustCompile(`(?i)\bno spec impact:\s*\S`)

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
// directory (a folder word split at - _ . counts), or Markdown whose name contains spec, concept or requirements.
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
	words := strings.FieldsFunc(strings.ToLower(path.Dir(file)), func(r rune) bool {
		return r == '/' || r == '-' || r == '_' || r == '.'
	})
	return slices.ContainsFunc(specDirs, func(d string) bool { return slices.Contains(words, d) })
}

// mdPathRe finds the Markdown paths a decision links.
var mdPathRe = regexp.MustCompile(`[A-Za-z0-9_./\-]+\.md\b`)

// rejectedLinks names each Markdown path the decision links that no changed spec document accounts for, and why;
// the reason follows from the linked path alone.
func rejectedLinks(decision string) string {
	var out []string
	for _, p := range mdPathRe.FindAllString(decision, -1) {
		reason := "not a spec document"
		if IsSpecDoc(p) {
			reason = "no changed file has exactly this path; link the full repo path of a changed file"
		}
		out = append(out, p+" ("+reason+")")
	}
	if len(out) == 0 {
		return ""
	}
	return " [not accepted: " + strings.Join(out, "; ") + "]"
}

// sameSpecRe marks a decision that continues the previous one: it says "same spec" or "same section".
var sameSpecRe = regexp.MustCompile(`(?i)\bsame\s+(?:spec|section|doc|document)\b`)

// undocumented are the decisions that link no spec or concept document the PR changes and give no "no spec impact:
// <reason>"; a decision that says "same spec" or "same section" right after one that links a changed document
// counts as linked to it.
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
		case noSpecImpactRe.MatchString(d):
			linked = false
		case linked && sameSpecRe.MatchString(d):
		default:
			linked = false
			suffix := rejectedLinks(d)
			if suffix != "" {
				suffix = " " + oneLine(suffix, TextLimit/2)
			}
			out = append(out, oneLine(d, max(TextLimit-len([]rune(suffix)), 0))+suffix)
		}
	}
	return out
}

// unlisted is the missing entry for the run's recorded decisions when the body names fewer than were recorded; ""
// when the count suffices (SCENARIOS OC-68).
func unlisted(recorded, items []string) string {
	if len(recorded) <= len(items) {
		return ""
	}
	return fmt.Sprintf("%d decisions recorded with fanin_decide, %d named under Decisions (self); not found there "+
		"(candidates): %s", len(recorded), len(items), strings.Join(unnamed(recorded, items), "; "))
}

// unnamed are the recorded questions no item quotes, each item naming at most one; a hint, never the verdict.
func unnamed(recorded, items []string) []string {
	free := make([]string, len(items))
	for i, it := range items {
		free[i] = normalized(it)
	}
	var out []string
	for _, q := range recorded {
		i := slices.IndexFunc(free, func(it string) bool { return strings.Contains(it, normalized(q)) })
		if i < 0 {
			out = append(out, q)
			continue
		}
		free = slices.Delete(free, i, i+1)
	}
	return out
}

// normalized is s in lower case with single spaces.
func normalized(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// MissingDecisions are the decisions the PR description body does not carry: its items without a changed spec
// document among files, and the recorded questions it names too few of (SCENARIOS OC-52, OC-68, AW-66).
func MissingDecisions(body string, recorded, files []string) []string {
	items := Decisions(body)
	missing := undocumented(items, files)
	if u := unlisted(recorded, items); u != "" {
		missing = append(missing, u)
	}
	return missing
}

// writeDecisionSpecs adds the run's recorded decisions and the PR body's decisions that link no changed spec
// document and returns the missing ones; a body and run without decisions read nothing, an unreadable file list
// is an error.
func (r *Reviewer) writeDecisionSpecs(ctx context.Context, b *strings.Builder, req Request, body string) ([]string,
	error) {
	decisions := Decisions(body)
	if len(req.Decisions) > 0 {
		b.WriteString("\n## Decisions recorded with fanin_decide (computed by fanind)\n\nThe run recorded these " +
			"decisions. Check that each one is named under Decisions (self) and that the PR's spec, concept or " +
			"requirements change states the chosen behaviour, or that its item says \"no spec impact: <reason>\" " +
			"with a reason that holds:\n")
		for _, d := range req.Decisions {
			fmt.Fprintf(b, "- %s\n", oneLine(d, TextLimit))
		}
	}
	var files []string
	if len(decisions) > 0 {
		var err error
		if files, err = r.forge.Files(ctx, req.Repo, req.Number); err != nil {
			return nil, fmt.Errorf("review: read the files of %s#%d for the decision spec check: %w", req.Repo,
				req.Number, err)
		}
	}
	missing := MissingDecisions(body, req.Decisions, files)
	if len(missing) == 0 {
		return nil, nil
	}
	fmt.Fprintf(b, "\n## %s\n\nThese decisions link no spec or concept document this PR changes, or were "+
		"recorded and not named in the PR's Decisions (self) section:\n", DecisionSpecHeader)
	for _, d := range missing {
		fmt.Fprintf(b, "- %s\n", oneLine(d, TextLimit))
	}
	b.WriteString("Each decision a worker or the owner took belongs in the spec, concept or requirements document " +
		"of the affected feature, changed in the same PR, and the section links it; a decision that changes nothing " +
		"a spec states says \"no spec impact: <reason>\" instead. Name them in the verdict comment as one open " +
		"must-fix blocker with the id `" + decisionBlockerID + "` and mark the PR not ready: fanind requires this link itself, " +
		"apart from the blocking rule, so the blocker needs no impact. Fanind computed this list; do not recompute it. For the decisions not listed, " +
		"check that the linked spec change really states the chosen behaviour; a gap there is a minor finding. A decision whose only link is a spec " +
		"section the PR does not change, saying the spec already states it, stays on this list: the worker moves it out " +
		"of Decisions (self) as a note.\n")
	return missing, nil
}

// decisionBlockerID is the stable ID of the blocker fanind raises for decisions without a spec change.
const decisionBlockerID = model.BlockerDecisionSpec

// unspecified turns a ready verdict into not ready while decisions lack their spec change: it returns the verdict
// and the blockers with fanind's own must-fix blocker, which replaces an earlier one of the same ID.
func unspecified(verdict Verdict, blockers []model.Blocker, missing []string) (Verdict, []model.Blocker) {
	if verdict != Ready || len(missing) == 0 {
		return verdict, blockers
	}
	blockers = slices.DeleteFunc(slices.Clone(blockers), func(b model.Blocker) bool { return b.ID == decisionBlockerID })
	return NotReady, append(blockers, decisionBlocker(missing))
}

// decisionBlocker is fanind's own blocker for the decisions missing without a spec change.
func decisionBlocker(missing []string) model.Blocker {
	return model.Blocker{
		ID:    decisionBlockerID,
		Class: model.BlockerMustFix,
		Summary: fmt.Sprintf("%d decisions without a spec change in this PR: %s", len(missing),
			oneLine(strings.Join(missing, "; "), TextLimit)),
		Evidence: "the PR body's Decisions (self) section links no spec or concept document this PR changes, or " +
			"names fewer decisions than the run recorded with fanin_decide",
		Acceptance: "each recorded decision is named under Decisions (self) and links a spec or concept document " +
			"the PR changes or says \"no spec impact: <reason>\"; a non-decision note moves out of Decisions (self)",
		Status:    model.BlockerOpen,
		RuleQuote: decisionRule,
	}
}

// decisionRule is the rule quote of fanind's decision blocker, so the ledger admits it in any round.
const decisionRule = "each recorded decision is named under Decisions (self) and links a spec change of the PR " +
	"(SCENARIOS OC-52)"

// raiseOwn adds fanind's own blockers to a parsed review: the decision blocker turns a ready verdict into not ready
// (OC-52), the feature map blocker makes any verdict not ready (VF-67). Each replaces a blocker of its ID; the
// result text ends with their lines and the status names their summaries.
func raiseOwn(res *Result, verdict Verdict, text string, ev evidence) (Verdict, string) {
	if v, bl := unspecified(verdict, res.Blockers, ev.undocumented); v != verdict {
		verdict, res.Blockers = v, bl
		res.Own, res.OwnMissing = append(res.Own, bl[len(bl)-1]), ev.undocumented
	}
	if ev.invalidMap != nil {
		b := ev.invalidMap.blocker()
		res.Blockers = append(slices.DeleteFunc(slices.Clone(res.Blockers), func(x model.Blocker) bool {
			return x.ID == b.ID
		}), b)
		verdict, res.Own = NotReady, append(res.Own, b)
	}
	if len(res.Own) == 0 {
		return verdict, text
	}
	lines, summaries := make([]string, 0, len(res.Own)), make([]string, 0, len(res.Own))
	for _, b := range res.Own {
		lines, summaries = append(lines, blockerLine(b)), append(summaries, b.Summary)
	}
	res.StatusText = oneLine(strings.Join(summaries, "; "), DescriptionLimit)
	add := " " + oneLine(strings.Join(lines, " "), TextLimit/2)
	return verdict, oneLine(text, TextLimit-len([]rune(add))) + add
}

// ownIDs are the IDs fanind raises or asks the reviewer for on this review (see raiseOwn and writeDecisionSpecs).
func ownIDs(ev evidence) []string {
	var ids []string
	if len(ev.undocumented) > 0 {
		ids = append(ids, decisionBlockerID)
	}
	if ev.invalidMap != nil {
		ids = append(ids, ev.invalidMap.blocker().ID)
	}
	return ids
}

// strangeOwn refuses a review that names a blocker under a ledger.OwnPrefix ID fanind never raised for the PR: one
// neither in the ledger nor among own. Such an entry would pass for fanind's own (VF-67).
func strangeOwn(blockers, prev []model.Blocker, own []string) error {
	var ids []string
	standing := false
	for _, b := range blockers {
		if !ledger.Own(b) || slices.Contains(own, b.ID) ||
			slices.ContainsFunc(prev, func(p model.Blocker) bool { return p.ID == b.ID }) {
			continue
		}
		ids, standing = append(ids, b.ID), standing || stands(b)
	}
	if len(ids) == 0 {
		return nil
	}
	return strangeOwnError{ids: ids, standing: standing, ue: unreadableError{reason: fmt.Sprintf("names the blockers "+
		"%v under IDs starting with %s, which only fanind gives and fanind never raised on this PR; list each under "+
		"an ID of your own", ids, ledger.OwnPrefix)}}
}

// heldOf are the IDs of first's blockers that fanind gave itself (HeldPrefix): the retry may list them again.
func heldOf(first firstAnswer) []string {
	var ids []string
	for _, b := range first.blockers {
		if strings.HasPrefix(b.ID, HeldPrefix) {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

// retryOf is what the correction retry after err builds on and the note it gets (see strangeOwnError.retry).
func retryOf(first firstAnswer, err error) (firstAnswer, string) {
	if se := (strangeOwnError{}); errors.As(err, &se) {
		return se.retry(first)
	}
	return first, first.note()
}

// strangeOwnError is the unreadable review of strangeOwn.
type strangeOwnError struct {
	// ids are the IDs fanind never raised; standing is true when one of them blocks.
	ids      []string
	standing bool
	ue       unreadableError
}

func (e strangeOwnError) Error() string { return e.ue.Error() }
func (e strangeOwnError) Unwrap() error { return e.ue }

// retry is what the correction retry builds on: the first answer without the strange entries, which no answer
// enters. When one of them blocked, the retry cannot be ready, so leaving it out closes nothing.
func (e strangeOwnError) retry(first firstAnswer) (firstAnswer, string) {
	first.blockers = slices.DeleteFunc(slices.Clone(first.blockers), func(b model.Blocker) bool {
		return slices.Contains(e.ids, b.ID)
	})
	note := first.note()
	if e.standing {
		first.unparsed = true
		note += fmt.Sprintf("\nYour first answer blocked under %v. List that finding again under an ID of your own "+
			"and keep the verdict `%s`; a ready verdict now is unreadable.\n", e.ids, NotReady)
	}
	return first, note
}

// blockerLine is a fanind blocker as the worker reads it: ID, class, summary, evidence and acceptance, verbatim.
func blockerLine(b model.Blocker) string {
	return fmt.Sprintf("%s (%s): %s. Evidence: %s. Done when: %s", b.ID, b.Class, b.Summary, b.Evidence, b.Acceptance)
}

// BlockerComment is the follow-up comment that carries fanind's own blockers and the review's other open ones; it
// reads as a not-ready review, so the worker's nudge and the owner see it as the newest review comment (SCENARIOS
// OC-52, VF-67).
func BlockerComment(own, others []model.Blocker, missing []string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "## %s: fanind blocker\n\nfanind added its own blockers; the review is not ready.\n\n"+
		"### Blockers\n\n", CommentMark)
	for _, b := range append(slices.Clone(own), others...) {
		fmt.Fprintf(&sb, "- `%s` (%s): %s\n  - Evidence: %s\n  - Done when: %s\n", b.ID, b.Class, b.Summary, b.Evidence,
			b.Acceptance)
	}
	if len(missing) > 0 {
		sb.WriteString("\nDecisions without a spec change:\n")
		for _, d := range missing {
			fmt.Fprintf(&sb, "- %s\n", oneLine(d, TextLimit))
		}
	}
	fmt.Fprintf(&sb, "\n%s: %s\n", VerdictLabel, NotReady)
	return sb.String()
}
