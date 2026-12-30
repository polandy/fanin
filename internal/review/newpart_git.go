package review

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// unproven says why what the new part since builds on is not proven: a review of chain read the PR from a merge base
// no longer on the base (a rewritten base leaves PR content nobody read), the branch was rewritten, or a merge from
// the newest whole review chain[0] to the head merged another branch or is not clean.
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
	whole := chain[0].Head
	_, ancestor, err := r.gitAsk(ctx, dir, "merge-base", "--is-ancestor", since, pr.HeadSHA)
	if err == nil && ancestor && whole != since {
		_, ancestor, err = r.gitAsk(ctx, dir, "merge-base", "--is-ancestor", whole, since)
	}
	if err != nil || !ancestor {
		return FallbackRewritten, err
	}
	out, err := r.gitOut(ctx, dir, "rev-list", "--first-parent", "--parents", whole+".."+pr.HeadSHA)
	if err != nil {
		return "", err
	}
	merges, err := secondParents(out, whole, since, pr.HeadSHA)
	if err != nil || len(merges) == 0 {
		return "", err
	}
	return r.mergesWhy(ctx, dir, base, merges)
}

// mergesWhy says why merges are no proof: one merged a branch that is not on base, or is not clean.
func (r *Reviewer) mergesWhy(ctx context.Context, dir, base string, merges []merge) (string, error) {
	for _, m := range merges {
		if _, on, err := r.gitAsk(ctx, dir, "merge-base", "--is-ancestor", m.second, base); err != nil || !on {
			return FallbackNotBase, err
		}
		if why, err := r.mergeWhy(ctx, dir, m); err != nil || why != "" {
			return why, err
		}
	}
	return "", nil
}

// gitDiffCmd is git's diff command; noMergeDiff and numstatFlag are its flags the new part reads with.
const (
	gitDiffCmd  = "diff"
	noMergeDiff = "--diff-merges=off"
	numstatFlag = "--numstat"
)

// pinnedDiff keeps the config from hiding a change of the new part: no rename pairing, submodule ignore, filter or
// external diff.
var pinnedDiff = []string{"--no-renames", "--ignore-submodules=none", "--no-textconv", "--no-ext-diff"}

// mergeWhy says why merge m is not clean, from trees and blob ids only, so no setting, attribute or merge driver of
// the clone counts: it has more than one merge base M, both sides changed a path since M, or a path of m is not the
// base side's where that side changed it and the PR side's elsewhere.
func (r *Reviewer) mergeWhy(ctx context.Context, dir string, m merge) (string, error) {
	out, err := r.gitOut(ctx, dir, noReplaceObjects, "merge-base", "--all", m.first, m.second)
	if err != nil {
		return "", err
	}
	bases := strings.Fields(out)
	if len(bases) == 0 || slices.ContainsFunc(bases, func(s string) bool { return !shaPattern.MatchString(s) }) {
		return "", fmt.Errorf("%w: merge base of %s and %s is %q", ErrUnreadable, m.first, m.second, out)
	}
	if len(bases) > 1 {
		return FallbackMergeBases, nil
	}
	ours, err := r.treeDiff(ctx, dir, bases[0], m.first)
	if err != nil {
		return "", err
	}
	theirs, err := r.treeDiff(ctx, dir, bases[0], m.second)
	if err != nil {
		return "", err
	}
	for path := range theirs {
		if _, both := ours[path]; both {
			return FallbackConflict, nil
		}
	}
	// with no path changed on both sides, m equals its PR side but where the base side changed a path
	got, err := r.treeDiff(ctx, dir, m.first, m.commit)
	if err != nil || !maps.Equal(got, theirs) {
		return FallbackMergeEdit, err
	}
	return "", nil
}

// treeDiff is each path that differs between the trees of a and b, with its mode and blob id in b; a rename counts
// with both names.
func (r *Reviewer) treeDiff(ctx context.Context, dir, a, b string) (map[string]string, error) {
	out, err := r.gitOut(ctx, dir, noReplaceObjects, "diff-tree", "--no-renames", "--ignore-submodules=none", "-r",
		"-z", a, b)
	if err != nil {
		return nil, err
	}
	recs := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	paths := map[string]string{}
	for i := 0; i+1 < len(recs); i += 2 {
		f := strings.Fields(recs[i])
		if len(f) != 5 || !strings.HasPrefix(f[0], ":") || recs[i+1] == "" {
			return nil, fmt.Errorf("%w: diff-tree record %q of %s..%s", ErrUnreadable, recs[i], a, b)
		}
		paths[recs[i+1]] = f[1] + " " + f[3]
	}
	if out != "" && len(recs)%2 != 0 {
		return nil, fmt.Errorf("%w: diff-tree of %s..%s ends in %q", ErrUnreadable, a, b, recs[len(recs)-1])
	}
	return paths, nil
}

// merge is a two-way merge commit of the first-parent chain with its parents.
type merge struct {
	commit, first, second string
}

// secondParents reads `git rev-list --first-parent --parents whole..head`: a first-parent chain from head down to a
// commit on whole that passes since, each a commit or a two-way merge. It returns the merges.
func secondParents(out, whole, since, head string) ([]merge, error) {
	var merged []merge
	next, passed := head, since == head || since == whole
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
		passed = passed || f[0] == since
		next = f[1]
	}
	if next != whole || !passed {
		return nil, fmt.Errorf("%w: the first-parent chain of %s ends at %s, not at the whole review's head %s, or "+
			"misses the ready head %s", ErrUnreadable, head, next, whole, since)
	}
	return merged, nil
}

// numstat reads `git ... --numstat -z` records: the files, their changed lines and how many are binary ("-", a size
// git does not count).
func numstat(out string) ([]string, int, int, error) {
	var files []string
	total, binaries := 0, 0
	for _, rec := range strings.Split(out, "\x00") {
		if rec = strings.Trim(rec, "\n"); rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 || f[2] == "" {
			return nil, 0, 0, fmt.Errorf("%w: numstat record %q", ErrUnreadable, rec)
		}
		if f[0] == "-" || f[1] == "-" {
			binaries++
		}
		for _, n := range f[:2] {
			if n == "-" {
				continue
			}
			v, err := strconv.Atoi(n)
			if err != nil {
				return nil, 0, 0, fmt.Errorf("%w: numstat record %q: %w", ErrUnreadable, rec, err)
			}
			total += v
		}
		files = append(files, f[2])
	}
	return files, total, binaries, nil
}

// numstatOf runs a numstat command of the new part, pinned so no config hides a change, over the given revisions.
func (r *Reviewer) numstatOf(ctx context.Context, dir string, cmd []string, revs ...string) (int, int, error) {
	out, err := r.gitOut(ctx, dir, slices.Concat([]string{noReplaceObjects}, cmd, pinnedDiff, revs)...)
	if err != nil {
		return 0, 0, err
	}
	_, lines, binaries, err := numstat(out)
	return lines, binaries, err
}
