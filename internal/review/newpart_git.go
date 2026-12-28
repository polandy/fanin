package review

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// unproven says why what the new part since builds on is not proven: a review of chain read the PR from a merge base
// no longer on the base (a rewritten base leaves PR content nobody read), the branch was rewritten, or a merge from
// the newest whole review chain[0] to the head merged another branch or had a conflict.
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

// mergesWhy says why merges are no proof: one merged a branch that is not on base, or had a conflict.
func (r *Reviewer) mergesWhy(ctx context.Context, dir, base string, merges []merge) (string, error) {
	pins, err := r.remergePins(ctx, dir)
	if err != nil {
		return "", err
	}
	for _, m := range merges {
		if _, on, err := r.gitAsk(ctx, dir, "merge-base", "--is-ancestor", m.second, base); err != nil || !on {
			return FallbackNotBase, err
		}
		if conflict, err := r.conflicted(ctx, dir, pins, m); err != nil || conflict {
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

// conflicted reports whether git's own re-merge of merge m, run with pins, conflicts. Its hand resolution can put any
// size of change into the PR, yet the re-merge diff may count a line or two of it (a kept side of a deleted file or
// block, a binary file), so no limit can be trusted for it.
func (r *Reviewer) conflicted(ctx context.Context, dir string, pins []string, m merge) (bool, error) {
	_, clean, err := r.gitAsk(ctx, dir, slices.Concat(pins, []string{noReplaceObjects, "merge-tree", "--write-tree",
		"--no-messages", m.first, m.second})...)
	return err == nil && !clean, err
}

// Merge driver settings the re-merge pins: the built-in text driver, and false for every driver a setting could name.
const (
	mergeDriverPrefix = "merge."
	mergeDriverSuffix = ".driver"
	failingDriver     = "=false"
)

// remergePins are git's global options for a re-merge that no merge setting settles: attributes from the empty tree,
// none from a global file, the text driver as merge.default, no renormalizing, and the union driver and every merge
// driver of the clone's config replaced by one that fails, so a conflict that only $GIT_DIR/info/attributes or a
// driver resolved stays a conflict.
func (r *Reviewer) remergePins(ctx context.Context, dir string) ([]string, error) {
	out, found, err := r.gitAsk(ctx, dir, "config", "--null", "--name-only", "--get-regexp",
		`^merge\..*\.driver$`)
	if err != nil {
		return nil, err
	}
	empty, err := r.gitOut(ctx, dir, "hash-object", "-t", "tree", os.DevNull)
	if err != nil {
		return nil, err
	}
	if empty = strings.TrimSpace(empty); !shaPattern.MatchString(empty) {
		return nil, fmt.Errorf("%w: the empty tree of the clone is %q", ErrUnreadable, empty)
	}
	pins := []string{"-c", "core.attributesFile=" + os.DevNull, "-c", "merge.default=text", "-c",
		"merge.renormalize=false", "-c", mergeDriverPrefix + "union" + mergeDriverSuffix + failingDriver}
	for _, key := range strings.Split(out, "\x00") {
		if !found || key == "" {
			continue
		}
		if len(key) <= len(mergeDriverPrefix+mergeDriverSuffix) || !strings.HasPrefix(key, mergeDriverPrefix) ||
			!strings.HasSuffix(key, mergeDriverSuffix) {
			return nil, fmt.Errorf("%w: merge driver key %q", ErrUnreadable, key)
		}
		pins = append(pins, "-c", key+failingDriver)
	}
	return append(pins, "--attr-source="+empty), nil
}

// merge is a two-way merge commit of the first-parent chain with its parents.
type merge struct {
	first, second string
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
			merged = append(merged, merge{first: f[1], second: f[2]})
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
