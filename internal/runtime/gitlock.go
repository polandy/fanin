package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

const (
	gitProgram    = "git"
	gitDirFlag    = "-C"
	gitConfigFlag = "-c"
)

// refUpdating are the git subcommands that write refs or worktree metadata in a clone's shared git dir.
var refUpdating = []string{"fetch", "pull", "push", "worktree", "branch", "update-ref", "tag", "remote", "gc", "pack-refs"}

const (
	// GitLockRetries is how often a ref-updating git call that met a held lock is run again before the error surfaces.
	GitLockRetries = 3
	// GitLockRetryDelay is the pause on the injected clock before each such retry.
	GitLockRetryDelay = 2 * time.Second
)

// refLockMarkers are the stderr texts of a git call that met a lock held by another process.
var refLockMarkers = []string{"cannot lock ref", "unable to update local ref", "Unable to create '", ".lock': File exists"}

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
}{locks: map[string]chan struct{}{}}

type serialised struct {
	inner Runner
	clk   clock.Clock
}

// SerialiseGit wraps inner so ref-updating git calls in one clone, its worktrees included, run one at a time.
// A call that still meets a held lock (another process) is retried GitLockRetries times, GitLockRetryDelay
// apart on clk, with the clone's lock released while it waits. Calls in other clones and every other command pass through.
func SerialiseGit(inner Runner, clk clock.Clock) Runner { return serialised{inner: inner, clk: clk} }

// Run waits for the clone's lock before a ref-updating git call and releases it when the call ends.
func (s serialised) Run(ctx context.Context, cmd Cmd) (Result, error) {
	dir, ok := refUpdatingDir(cmd)
	if !ok {
		return s.inner.Run(ctx, cmd)
	}
	lock := gitLock(commonDir(dir))
	for attempt := 0; ; attempt++ {
		res, err := s.once(ctx, lock, cmd)
		if err == nil || attempt >= GitLockRetries || !IsRefLockError(err) {
			return res, err
		}
		select {
		case <-s.clk.After(GitLockRetryDelay):
		case <-ctx.Done():
			return res, context.Cause(ctx)
		}
	}
}

func (s serialised) once(ctx context.Context, lock chan struct{}, cmd Cmd) (Result, error) {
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

// commonDir resolves the git dir dir shares with its worktrees by reading its .git entry: a directory is its own
// common dir, a `gitdir: <common>/worktrees/<name>` file points to the clone's. A dir that cannot be read is its own key.
func commonDir(dir string) string {
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return filepath.Clean(dir)
	}
	if info.IsDir() {
		return dotGit
	}
	b, err := os.ReadFile(dotGit)
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if err != nil || !ok {
		return filepath.Clean(dir)
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(dir, gitdir)
	}
	if filepath.Base(filepath.Dir(gitdir)) == "worktrees" {
		return filepath.Dir(filepath.Dir(gitdir))
	}
	return filepath.Clean(gitdir)
}
