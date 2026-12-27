package sched

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/polandy/fanin/internal/runtime"
)

// mergeParents is the parent count of a two-way merge commit.
const mergeParents = 2

// gitNo is the exit code of a git query that answers no: a merge with conflicts.
const gitNo = 1

// ErrNotPure is a commit that is more than a clean merge of the base; the error text says why.
var ErrNotPure = errors.New("not a pure merge of the base")

// ErrMergeConflicts is a merge of two commits that conflicts, so it has no tree.
var ErrMergeConflicts = errors.New("sched: the merge conflicts")

// errGitAnswer is a git answer that cannot be read; it is never a verdict.
var errGitAnswer = errors.New("sched: unreadable git answer")

var treePattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// gitRun runs one git command in a checkout and returns its stdout; a non-zero exit wraps *runtime.ExitError.
type gitRun func(ctx context.Context, args ...string) (string, error)

// commitParents returns the parents of commit, the first parent first.
func commitParents(ctx context.Context, git gitRun, commit string) ([]string, error) {
	out, err := git(ctx, "rev-list", "--parents", "-n", "1", commit)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(out)
	if len(ids) == 0 || ids[0] != commit {
		return nil, fmt.Errorf("%w: git rev-list --parents of %s answered %q; fetch the branch again", errGitAnswer, commit,
			out)
	}
	return ids[1:], nil
}

// mergeTree returns the tree of a fresh merge of second into first; ErrMergeConflicts is a conflict, any other error no
// verdict.
func mergeTree(ctx context.Context, git gitRun, first, second string) (string, error) {
	out, clean, err := gitAsk(ctx, git, "merge-tree", "--write-tree", first, second)
	if err != nil {
		return "", err
	}
	if !clean {
		return "", fmt.Errorf("%w: %s and %s", ErrMergeConflicts, first, second)
	}
	tree, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if !treePattern.MatchString(tree) {
		return "", fmt.Errorf("%w: git merge-tree of %s and %s answered %q; check the git version (2.38 or newer)",
			errGitAnswer, first, second, out)
	}
	return tree, nil
}

// pureMerge is nil when merge commit holds exactly what a fresh, clean merge of its parents first and second gives;
// ErrNotPure says what differs, any other error is no verdict.
func pureMerge(ctx context.Context, git gitRun, commit, first, second string) error {
	tree, err := mergeTree(ctx, git, first, second)
	if errors.Is(err, ErrMergeConflicts) {
		return fmt.Errorf("%w: %s and %s conflict", ErrNotPure, first, second)
	}
	if err != nil {
		return err
	}
	got, err := git(ctx, "rev-parse", commit+"^{tree}")
	if err != nil {
		return err
	}
	if strings.TrimSpace(got) != tree {
		return fmt.Errorf("%w: %s holds changes a fresh merge does not", ErrNotPure, commit)
	}
	return nil
}

// gitAsk runs a git query: exit 0 is yes, exit 1 is no, anything else an error.
func gitAsk(ctx context.Context, git gitRun, args ...string) (string, bool, error) {
	out, err := git(ctx, args...)
	var exit *runtime.ExitError
	switch {
	case err == nil:
		return out, true, nil
	case errors.As(err, &exit) && exit.Code == gitNo:
		return out, false, nil
	default:
		return "", false, err
	}
}
