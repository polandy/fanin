package review

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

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
