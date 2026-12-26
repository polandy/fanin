package hygiene

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/runtime"
)

const (
	mergeHeadRef = "MERGE_HEAD"
	// mergeConflicted is git merge's exit code for a merge it started and left open; a refused one exits otherwise.
	mergeConflicted = 1
	// refMissing is the exit code of rev-parse -q --verify for a ref that does not exist.
	refMissing = 1
	// statusPrefix is the length of "XY " before the path of a porcelain status line.
	statusPrefix = 3
)

// ErrStatus is a worktree whose state could not be read; it is never taken for a clean one (SCENARIOS PH-24).
var ErrStatus = errors.New("hygiene: worktree state unreadable")

// InUse is a worktree with uncommitted work of someone else: hygiene merges, aborts and resets nothing in it.
type InUse struct {
	Dir string
	// Files are the changed tracked files as git status names them.
	Files []string
	// Merging is set when a merge hygiene did not start is in progress.
	Merging bool
}

// inUse reads whether dir has changed tracked files or a merge in progress; nil means neither. Untracked files do not
// count: git merge never overwrites them.
func (t Tidy) inUse(ctx context.Context, dir string) (*InUse, error) {
	// Without the optional lock the read never makes a git command of the worker fail.
	out, err := t.git(ctx, dir, "--no-optional-locks", "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStatus, err)
	}
	use := InUse{Dir: dir}
	for line := range strings.Lines(out) {
		line = strings.TrimSuffix(line, "\n")
		if len(line) <= statusPrefix || line[statusPrefix-1] != ' ' {
			return nil, fmt.Errorf("%w: git status in %s answered %q, want \"XY <path>\"", ErrStatus, dir, line)
		}
		use.Files = append(use.Files, line[statusPrefix:])
	}
	if use.Merging, err = t.merging(ctx, dir); err != nil {
		return nil, err
	}
	if len(use.Files) == 0 && !use.Merging {
		return nil, nil
	}
	return &use, nil
}

// merging reports whether a merge is in progress in dir.
func (t Tidy) merging(ctx context.Context, dir string) (bool, error) {
	_, err := t.git(ctx, dir, "rev-parse", "-q", "--verify", mergeHeadRef)
	if err != nil && !exited(err, refMissing) {
		return false, fmt.Errorf("%w: %w", ErrStatus, err)
	}
	return err == nil, nil
}

// mergeFailed ends a merge that failed with mergeErr. Only a conflict of that very merge is aborted: git refuses to
// start one, with another exit code, while the worker's own is open. A refused merge is the tree in use when work
// appeared since the check, else an error.
func (t Tidy) mergeFailed(ctx context.Context, dir string, mergeErr error) (caughtUp, error) {
	if exited(mergeErr, mergeConflicted) {
		open, err := t.merging(ctx, dir)
		if err != nil {
			return caughtUp{}, err
		}
		if open {
			if _, err := t.git(ctx, dir, "merge", "--abort"); err != nil {
				return caughtUp{}, fmt.Errorf("%w: abort the conflicting merge in %s: %w; run git merge --abort there",
					ErrGit, dir, err)
			}
			return caughtUp{conflict: true}, nil
		}
	}
	if use, err := t.inUse(ctx, dir); err != nil || use != nil {
		return caughtUp{inUse: use}, err
	}
	return caughtUp{}, fmt.Errorf("%w: merge in %s: %w", ErrGit, dir, mergeErr)
}

// exited reports whether err is a process that ran and exited with code.
func exited(err error, code int) bool {
	var ee *runtime.ExitError
	return errors.As(err, &ee) && ee.Code == code
}
