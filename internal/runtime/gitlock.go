package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	gitProgram    = "git"
	gitDirFlag    = "-C"
	gitConfigFlag = "-c"
	gitCommonDir  = "--git-common-dir"
)

// refUpdating are the git subcommands that write refs or worktree metadata in a clone's shared git dir.
var refUpdating = []string{"fetch", "pull", "push", "worktree", "branch", "update-ref", "tag", "remote", "gc", "pack-refs"}

// refLockMarkers are the stderr texts of a git call that met a lock held by another process.
var refLockMarkers = []string{"cannot lock ref", "Unable to create '", ".lock': File exists"}

// IsRefLockError reports whether err is a git failure over a ref or file lock held by another process.
func IsRefLockError(err error) bool {
	var ee *ExitError
	if !errors.As(err, &ee) {
		return false
	}
	return slices.ContainsFunc(refLockMarkers, func(m string) bool { return strings.Contains(ee.StderrTail, m) })
}

// gitLocks hands out one lock per shared git dir for the whole process; a channel lets a waiter honour its ctx.
var gitLocks = struct {
	mu    sync.Mutex
	locks map[string]chan struct{}
	dirs  map[string]string
}{locks: map[string]chan struct{}{}, dirs: map[string]string{}}

type serialised struct{ inner Runner }

// SerialiseGit wraps inner so ref-updating git calls in one clone, its worktrees included, run one at a time.
// Calls in other clones and every other command pass through.
func SerialiseGit(inner Runner) Runner { return serialised{inner: inner} }

// Run waits for the clone's lock before a ref-updating git call and releases it when the call ends.
func (s serialised) Run(ctx context.Context, cmd Cmd) (Result, error) {
	dir, ok := refUpdatingDir(cmd)
	if !ok {
		return s.inner.Run(ctx, cmd)
	}
	lock := gitLock(s.commonDir(ctx, dir))
	select {
	case lock <- struct{}{}:
	case <-ctx.Done():
		return Result{}, context.Cause(ctx)
	}
	defer func() { <-lock }()
	return s.inner.Run(ctx, cmd)
}

// refUpdatingDir returns the directory of a `git [-C dir] [-c k=v] <subcommand>` call that updates refs.
func refUpdatingDir(cmd Cmd) (string, bool) {
	if len(cmd.Argv) == 0 || filepath.Base(cmd.Argv[0]) != gitProgram {
		return "", false
	}
	dir := cmd.Dir
	args := cmd.Argv[1:]
	for len(args) > 0 {
		switch {
		case args[0] == gitDirFlag && len(args) > 1:
			dir, args = args[1], args[2:]
		case args[0] == gitConfigFlag && len(args) > 1:
			args = args[2:]
		case strings.HasPrefix(args[0], "-"):
			args = args[1:]
		default:
			return dir, slices.Contains(refUpdating, args[0])
		}
	}
	return "", false
}

func gitLock(key string) chan struct{} {
	gitLocks.mu.Lock()
	defer gitLocks.mu.Unlock()
	l, ok := gitLocks.locks[key]
	if !ok {
		l = make(chan struct{}, 1)
		gitLocks.locks[key] = l
	}
	return l
}

// commonDir resolves the git dir dir shares with its worktrees; a dir git cannot resolve is its own key.
func (s serialised) commonDir(ctx context.Context, dir string) string {
	gitLocks.mu.Lock()
	key, ok := gitLocks.dirs[dir]
	gitLocks.mu.Unlock()
	if ok {
		return key
	}
	res, err := s.inner.Run(ctx, Cmd{Argv: []string{gitProgram, gitDirFlag, dir, "rev-parse", "--path-format=absolute", gitCommonDir},
		Timeout: GitTimeout})
	key = strings.TrimSpace(string(res.Stdout))
	if err != nil || key == "" {
		return dir
	}
	gitLocks.mu.Lock()
	gitLocks.dirs[dir] = key
	gitLocks.mu.Unlock()
	return key
}
