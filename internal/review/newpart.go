package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pathglob"
)

// The limits of a review of the new part after a ready review (SCENARIOS OC-87).
const (
	// NewPartMaxLines is the most changed lines a new part may have.
	NewPartMaxLines = 400
	// NewPartMaxShare is the divisor of the PR's own changed lines a new part may reach: 2 is half.
	NewPartMaxShare = 2
	// NewPartRun is the most reviews of a part (new part or fix diff) since the newest whole review; the next review
	// after a ready one reads the whole PR. A fix diff does not reset the count.
	NewPartRun = 2
)

// NewPartHeader opens the prompt note of a review of the new part.
const NewPartHeader = "Review of the new part"

// NewPartGitLog is the log line of a git step of the new part that failed; the whole PR is reviewed.
const NewPartGitLog = "review: git could not read the new part since the ready review; the whole PR is reviewed"

// Why a review after a ready review reads the whole PR (Result.Fallback, SCENARIOS OC-87).
const (
	FallbackNoComment = "no finished ready review text of that head is kept"
	FallbackNoRecord  = "no record of the ready review"
	FallbackDecisions = "decisions added or removed"
	FallbackThird     = "every third review is whole"
	FallbackRewritten = "the branch was rewritten"
	FallbackNotBase   = "a merge of a branch that is not the base"
	FallbackGuarded   = "a guard, owner, migration or workflow path"
	FallbackLarge     = "over the line limit"
	FallbackShare     = "over half of the PR"
	FallbackEmpty     = "nothing new"
	FallbackGit       = "a git answer is unreadable"
	FallbackSkipped   = "a skipped head since the ready review"
	FallbackBase      = "another or no recorded base branch"
	FallbackBinary    = "a binary file of unknown size"
	FallbackMergeBase = "no recorded merge base on the base branch"
	FallbackConflict  = "a merge with a conflict"
	FallbackGrown     = "the PR's own diff grew past what the reviews read"
)

// migrationGlob is every path below a directory named migrations.
const migrationGlob = "**/migrations/"

// reading is what a run reads: the kind, the earlier head, the prompt note and why the whole PR is read.
type reading struct {
	kind     model.ReviewKind
	since    string
	note     string
	fallback string
}

// reading picks the fix diff of a not-ready review (OC-16), the new part since a ready one (OC-86) or the whole PR.
func (r *Reviewer) reading(ctx context.Context, req Request, pr forge.PR) (reading, error) {
	inc, err := r.incremental(ctx, req, pr)
	if err != nil {
		return reading{}, err
	}
	if inc != nil {
		return reading{kind: model.ReviewFixDiff, since: inc.head, note: incrementalNote(inc, pr.HeadSHA)}, nil
	}
	np, why, err := r.afterReady(ctx, req, pr)
	if err != nil {
		return reading{}, err
	}
	if np == nil {
		return reading{kind: model.ReviewWhole, fallback: why}, nil
	}
	return reading{kind: model.ReviewNewPart, since: np.since, note: newPartNote(np, pr.HeadSHA)}, nil
}

// newPart is what a PR changed of its own since a ready review, and that review's comment.
type newPart struct {
	since, body, patch string
	lines              int
}

// afterReady returns the new part since req.Since when its newest fanin/review is a success, or why the whole PR is
// read instead; both are empty when req.Since has no ready review.
func (r *Reviewer) afterReady(ctx context.Context, req Request, pr forge.PR) (*newPart, string, error) {
	since := req.Since
	if since == "" || since == pr.HeadSHA || !shaPattern.MatchString(since) {
		return nil, "", nil
	}
	if ok, err := r.ready(ctx, req.Repo, since); err != nil || !ok {
		return nil, "", err
	}
	body, ok := r.texts.ready(ctx, req, ranHead(req.History, since))
	if !ok {
		return nil, FallbackNoComment, nil
	}
	chain, why := historyWhy(req.History, since, DecisionsKey(pr.Body), pr.BaseBranch)
	if why != "" {
		return nil, why, nil
	}
	np, why, err := r.readNewPart(ctx, req.Dir, pr, since, chain)
	if err != nil {
		slog.WarnContext(ctx, NewPartGitLog, "task_id", req.TaskID, "run_id", req.RunID, "project", req.Project,
			"pr", req.Number, "err", err)
		return nil, FallbackGit, nil
	}
	if np != nil {
		np.body = body
	}
	return np, why, nil
}

// historyWhy returns the reviews the new part since builds on, from the newest whole review up to since with the
// carried base merges among them, or why the whole PR is read: one of them lacks a record or saw another base branch,
// one that ran saw other decisions, a head since was skipped, or NewPartRun reviews of a part follow the whole one.
// Carried and skipped reviews read no PR, so they set no decisions baseline and do not count; a carry's merge base
// and base branch still count, as its merge took base commits as base content.
func historyWhy(h []PastReview, since, decisions, base string) ([]PastReview, string) {
	i := ranReview(h, since)
	w := i
	for w >= 0 && h[w].Kind != model.ReviewWhole {
		w--
	}
	if w < 0 {
		return nil, FallbackNoRecord
	}
	if skippedSince(h, i, since) {
		return nil, FallbackSkipped
	}
	s := len(h) - 1
	for h[s].Head != since {
		s--
	}
	if why := carriedWhy(h[w : s+1]); why != "" {
		return nil, why
	}
	// a carried base merge read no PR, so it sets no decisions baseline, but its merge base and base branch count
	chain := slices.DeleteFunc(slices.Clone(h[w:s+1]), func(p PastReview) bool { return p.Kind == model.ReviewSkipped })
	for _, p := range chain {
		read := p.Kind != model.ReviewCarried
		switch {
		case read && p.Decisions == "":
			return nil, FallbackNoRecord
		case p.Base == "" || p.Base != base:
			return nil, FallbackBase
		case read && p.Decisions != decisions:
			return nil, FallbackDecisions
		case !shaPattern.MatchString(p.MergeBase):
			return nil, FallbackMergeBase
		}
	}
	if len(ran(h[w+1:])) >= NewPartRun {
		return nil, FallbackThird
	}
	return chain, ""
}

// carriedWhy says why a carried base merge in h, after its first entry, is no proof: it recorded no earlier head, or
// it carried a ready head other than the one just before it (the branch was reset to an older reviewed head), whose
// base, merge base, decisions and count the chain never compared.
func carriedWhy(h []PastReview) string {
	for j := 1; j < len(h); j++ {
		switch {
		case h[j].Kind != model.ReviewCarried:
		case h[j].Earlier == "":
			return FallbackNoRecord
		case h[j].Earlier != h[j-1].Head:
			return FallbackRewritten
		}
	}
	return ""
}

// ran is the reviews of h that read the PR.
func ran(h []PastReview) []PastReview {
	return slices.DeleteFunc(slices.Clone(h), func(p PastReview) bool { return notRun(p.Kind) })
}

// ranReview is the index in h of the newest review up to the last one of since that ran, skipping carried and
// skipped ones; -1 when since has no entry or none ran up to it.
func ranReview(h []PastReview, since string) int {
	i := len(h) - 1
	for i >= 0 && h[i].Head != since {
		i--
	}
	for i >= 0 && notRun(h[i].Kind) {
		i--
	}
	return i
}

// skippedSince reports a skipped head after h[i] up to the last entry of since: unlike a carry it has content of
// its own that no review read.
func skippedSince(h []PastReview, i int, since string) bool {
	s := len(h) - 1
	for s > i && h[s].Head != since {
		s--
	}
	return slices.ContainsFunc(h[i+1:s+1], func(p PastReview) bool { return p.Kind == model.ReviewSkipped })
}

// ranHead is the head whose kept text stands for since: a carry keeps no text, so it is the newest review up to since
// that ran, or since itself when none is recorded.
func ranHead(h []PastReview, since string) string {
	if i := ranReview(h, since); i >= 0 {
		return h[i].Head
	}
	return since
}

// notRun reports a review kind that read no PR: a carried base merge or a skipped head.
func notRun(k model.ReviewKind) bool {
	return k == model.ReviewCarried || k == model.ReviewSkipped
}

// readNewPart reads the new part since from git; an error is a git answer that is unreadable or odd.
func (r *Reviewer) readNewPart(ctx context.Context, dir string, pr forge.PR, since string,
	chain []PastReview) (*newPart, string, error) {
	span, base := since+".."+pr.HeadSHA, remote+"/"+pr.BaseBranch
	if why, err := r.unproven(ctx, dir, pr, since, chain); err != nil || why != "" {
		return nil, why, err
	}
	out, err := r.gitOut(ctx, dir, slices.Concat([]string{noReplaceObjects}, newPartStat, pinnedDiff, []string{span})...)
	if err != nil {
		return nil, "", err
	}
	files, lines, binaries, err := numstat(out)
	switch {
	case err != nil:
		return nil, "", err
	case len(files) == 0:
		return nil, FallbackEmpty, nil
	case binaries > 0:
		return nil, FallbackBinary, nil
	}
	guards, err := r.guardGlobs(ctx, dir, base)
	if err != nil {
		return nil, "", err
	}
	if slices.ContainsFunc(files, func(f string) bool {
		return slices.ContainsFunc(guards, func(g string) bool { return pathglob.Match(g, f) })
	}) {
		return nil, FallbackGuarded, nil
	}
	if lines > NewPartMaxLines {
		return nil, FallbackLarge, nil
	}
	own, ownBinaries, err := r.numstatOf(ctx, dir, ownDiff, base+"..."+pr.HeadSHA)
	switch {
	case err != nil:
		return nil, "", err
	case own == 0:
		return nil, "", fmt.Errorf("%w: the PR's own diff %s...%s has no changed lines; check the clone", ErrUnreadable,
			base, pr.HeadSHA)
	case lines*NewPartMaxShare > own:
		return nil, FallbackShare, nil
	}
	if why, err := r.grown(ctx, dir, pr.HeadSHA, since, chain[0], lines, own, ownBinaries); err != nil || why != "" {
		return nil, why, err
	}
	patch, err := r.gitOut(ctx, dir, slices.Concat([]string{noReplaceObjects, "log", "-p", "--first-parent",
		remergeDiff, "--reverse", "--format=commit %H parents %P%n%s"}, pinnedDiff,
		[]string{span})...)
	if err != nil {
		return nil, "", err
	}
	return &newPart{since: since, patch: patch, lines: lines}, "", nil
}

// newPartStat and ownDiff are the numstat commands of the own changes in a span and of the PR's own diff.
var (
	newPartStat = []string{"log", "--first-parent", remergeDiff, numstatFlag, "-z", "--format="}
	ownDiff     = []string{gitDiffCmd, numstatFlag, "-z"}
)

// grown says the PR's own diff, own lines with ownBinaries binary files at head, grew since the newest whole review
// whole by more than the reviews since then counted (the own changes of whole..head; lines when whole is since), or
// gained a binary file: PR content then entered that no review read, such as a merge driver's resolution.
func (r *Reviewer) grown(ctx context.Context, dir, head, since string, whole PastReview, lines, own,
	ownBinaries int) (string, error) {
	before, beforeBinaries, err := r.numstatOf(ctx, dir, ownDiff, whole.MergeBase, whole.Head)
	if err != nil {
		return "", err
	}
	counted := lines
	if whole.Head != since {
		if counted, _, err = r.numstatOf(ctx, dir, newPartStat, whole.Head+".."+head); err != nil {
			return "", err
		}
	}
	if own-before > counted || ownBinaries > beforeBinaries {
		return FallbackGrown, nil
	}
	return "", nil
}

// guardGlobs are the paths a new part may not touch: the fixed protected paths, quality.guard_paths, migrations and
// the base's owner-path list with the list itself.
func (r *Reviewer) guardGlobs(ctx context.Context, dir, base string) ([]string, error) {
	globs := slices.Concat(pathglob.ProtectedPaths, pathglob.WorkflowDirs, pathglob.VerifyScripts,
		pathglob.CIGuardPaths, r.cfg.GuardPaths, []string{migrationGlob})
	name := r.cfg.OwnerPathsFile
	if name == "" {
		return globs, nil
	}
	out, err := r.gitOut(ctx, dir, "show", base+":"+name)
	if err != nil {
		return nil, err
	}
	list, err := gate.ParseOwnerList([]byte(out))
	if err != nil {
		return nil, fmt.Errorf("%w: owner path list %s on %s: %w", ErrUnreadable, name, base, err)
	}
	return slices.Concat(globs, []string{name}, list.Owner, list.Checkable), nil
}

// DecisionsKey is the key of the PR body's decisions: equal keys have the same items, in any order.
func DecisionsKey(body string) string {
	items := Decisions(body)
	for i, d := range items {
		items[i] = normalized(d)
	}
	slices.Sort(items)
	sum := sha256.Sum256([]byte(strings.Join(items, "\n")))
	return hex.EncodeToString(sum[:])
}

// newPartNote tells the run at head at to judge the new part since the ready review np.since.
func newPartNote(np *newPart, at string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s: fanin reviewed head %s as ready. Since then the PR changed only what is below: the "+
		"task's own commits and, for each clean merge of the base, what it changed by hand (`git log -p --first-parent "+
		"--remerge-diff --reverse %s..%s`, %d changed lines). Judge this new part with the same blocking rule and the "+
		"same ledger; open any file it touches or that calls it, and check that it does not break what the earlier "+
		"review relied on. Do not review the rest again. The verdict covers the PR at this head.\n"+
		"Earlier review of %s:\n%s\n",
		NewPartHeader, np.since, np.since, at, np.lines, np.since, cut(np.body, EarlierLimit))
	patch := head(np.patch, DiffMax)
	if len(patch) < len(np.patch) {
		fmt.Fprintf(&b, "\nThe new part below is cut: only the first %d of %d bytes; read the rest with the git log "+
			"above.\n", DiffMax, len(np.patch))
	}
	b.WriteString("\n")
	writeFenced(&b, patch)
	return b.String()
}
