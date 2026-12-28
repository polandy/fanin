package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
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
	FallbackConflict  = "a conflicted path that no diff counts"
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

// historyWhy returns the reviews the new part since builds on, from the newest whole review to the newest one up to
// since that ran, or why the whole PR is read: one of them lacks a record or saw another base branch or other
// decisions, a head since was skipped, or NewPartRun reviews of a part follow the whole one. Carried and skipped
// reviews read no PR, so they neither set a baseline nor count.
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
	chain := ran(h[w : i+1])
	for _, p := range chain {
		switch {
		case p.Decisions == "":
			return nil, FallbackNoRecord
		case p.Base == "" || p.Base != base:
			return nil, FallbackBase
		case p.Decisions != decisions:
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
	out, err := r.gitOut(ctx, dir, slices.Concat([]string{noReplaceObjects, "log", "--first-parent", remergeDiff,
		numstatFlag, "-z", "--format="}, pinnedDiff, []string{span})...)
	if err != nil {
		return nil, "", err
	}
	files, lines, binary, err := numstat(out)
	switch {
	case err != nil:
		return nil, "", err
	case len(files) == 0:
		return nil, FallbackEmpty, nil
	case binary:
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
	out, err = r.gitOut(ctx, dir, slices.Concat([]string{noReplaceObjects, gitDiffCmd, numstatFlag, "-z"}, pinnedDiff,
		[]string{base + "..." + pr.HeadSHA})...)
	if err != nil {
		return nil, "", err
	}
	_, own, _, err := numstat(out)
	switch {
	case err != nil:
		return nil, "", err
	case own == 0:
		return nil, "", fmt.Errorf("%w: the PR's own diff %s...%s has no changed lines; check the clone", ErrUnreadable,
			base, pr.HeadSHA)
	case lines*NewPartMaxShare > own:
		return nil, FallbackShare, nil
	}
	patch, err := r.gitOut(ctx, dir, slices.Concat([]string{noReplaceObjects, "log", "-p", "--first-parent",
		remergeDiff, "--reverse", "--format=commit %H parents %P%n%s"}, pinnedDiff,
		[]string{span})...)
	if err != nil {
		return nil, "", err
	}
	return &newPart{since: since, patch: patch, lines: lines}, "", nil
}

// unproven says why what the new part since builds on is not proven: a review of chain read the PR from a merge base
// no longer on the base (a rewritten base leaves PR content nobody read), the branch was rewritten, or a merge in the
// span merged another branch or left a conflict no diff counts.
func (r *Reviewer) unproven(ctx context.Context, dir string, pr forge.PR, since string, chain []PastReview) (string,
	error) {
	base := remote + "/" + pr.BaseBranch
	for i, p := range chain {
		if slices.ContainsFunc(chain[:i], func(q PastReview) bool { return q.MergeBase == p.MergeBase }) {
			continue
		}
		if _, on, err := r.gitAsk(ctx, dir, noReplaceObjects, "merge-base", "--is-ancestor", p.MergeBase,
			base); err != nil || !on {
			return FallbackMergeBase, err
		}
	}
	_, ancestor, err := r.gitAsk(ctx, dir, "merge-base", "--is-ancestor", since, pr.HeadSHA)
	if err != nil || !ancestor {
		return FallbackRewritten, err
	}
	out, err := r.gitOut(ctx, dir, "rev-list", "--first-parent", "--parents", since+".."+pr.HeadSHA)
	if err != nil {
		return "", err
	}
	merges, err := secondParents(out, since, pr.HeadSHA)
	if err != nil {
		return "", err
	}
	for _, m := range merges {
		if _, on, err := r.gitAsk(ctx, dir, "merge-base", "--is-ancestor", m.second, base); err != nil || !on {
			return FallbackNotBase, err
		}
		if uncounted, err := r.uncounted(ctx, dir, m); err != nil || uncounted {
			return FallbackConflict, err
		}
	}
	return "", nil
}

// gitDiffCmd is git's diff command; remergeDiff and numstatFlag are its flags the new part reads with.
const (
	gitDiffCmd  = "diff"
	remergeDiff = "--remerge-diff"
	numstatFlag = "--numstat"
)

// pinnedDiff keeps the config from hiding a change of the new part: no rename pairing, submodule ignore, filter or
// external diff.
var pinnedDiff = []string{"--no-renames", "--ignore-submodules=none", "--no-textconv", "--no-ext-diff"}

// uncounted reports a path git's own re-merge of merge m leaves conflicted that the merge's re-merge diff does not
// count: a hand resolution that shows in no diff (a kept side of a modify/delete, a binary file resolved to one side)
// is new, yet would count 0 lines for every limit.
func (r *Reviewer) uncounted(ctx context.Context, dir string, m merge) (bool, error) {
	out, clean, err := r.gitAsk(ctx, dir, noReplaceObjects, "merge-tree", "--write-tree", "--name-only",
		"--no-messages", "-z", m.first, m.second)
	if err != nil || clean {
		return false, err
	}
	f := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(f) < 2 || !shaPattern.MatchString(f[0]) || slices.Contains(f[1:], "") {
		return false, fmt.Errorf("%w: merge-tree of %s and %s names no conflicted path: %q", ErrUnreadable, m.first,
			m.second, out)
	}
	out, err = r.gitOut(ctx, dir, slices.Concat([]string{noReplaceObjects, "show", numstatFlag, "-z", remergeDiff,
		"--format="}, pinnedDiff, []string{m.commit})...)
	if err != nil {
		return false, err
	}
	counted, _, _, err := numstat(out)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(f[1:], func(p string) bool { return !slices.Contains(counted, p) }), nil
}

// merge is a two-way merge commit of the first-parent chain with its parents.
type merge struct {
	commit, first, second string
}

// secondParents reads `git rev-list --first-parent --parents since..head`: a first-parent chain from head down to a
// commit on since, each a commit or a two-way merge. It returns the merges.
func secondParents(out, since, head string) ([]merge, error) {
	var merged []merge
	next := head
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || len(f) > mergeParents+1 || f[0] != next || slices.ContainsFunc(f, func(s string) bool {
			return !shaPattern.MatchString(s)
		}) {
			return nil, fmt.Errorf("%w: rev-list line %q does not continue the first-parent chain at %s", ErrUnreadable,
				line, next)
		}
		if len(f) == mergeParents+1 {
			merged = append(merged, merge{commit: f[0], first: f[1], second: f[2]})
		}
		next = f[1]
	}
	if next != since {
		return nil, fmt.Errorf("%w: the first-parent chain of %s ends at %s, not at the reviewed head %s",
			ErrUnreadable, head, next, since)
	}
	return merged, nil
}

// numstat reads `git ... --numstat -z` records: the files, their changed lines and whether one is binary ("-", a
// size git does not count).
func numstat(out string) ([]string, int, bool, error) {
	var files []string
	total, binary := 0, false
	for _, rec := range strings.Split(out, "\x00") {
		if rec = strings.Trim(rec, "\n"); rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 || f[2] == "" {
			return nil, 0, false, fmt.Errorf("%w: numstat record %q", ErrUnreadable, rec)
		}
		for _, n := range f[:2] {
			if n == "-" {
				binary = true
				continue
			}
			v, err := strconv.Atoi(n)
			if err != nil {
				return nil, 0, false, fmt.Errorf("%w: numstat record %q: %w", ErrUnreadable, rec, err)
			}
			total += v
		}
		files = append(files, f[2])
	}
	return files, total, binary, nil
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
		"task's own commits and, for each merge of the base, what it resolved by hand (`git log -p --first-parent "+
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
