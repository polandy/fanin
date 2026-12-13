package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
)

// gitFake answers rev-parse with <dir>/.git and blocks fetches that name a gate until the test releases it.
type gitFake struct {
	mu       sync.Mutex
	inflight int
	maxIn    int
	events   []string
	gates    map[string]chan struct{} // fetch dir -> release
	entered  chan string              // fetch dir, once its call runs
	reply    map[string]error         // fetch dir -> error
}

func newGitFake() *gitFake {
	return &gitFake{gates: map[string]chan struct{}{}, entered: make(chan string, 8), reply: map[string]error{}}
}

func (f *gitFake) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	dir, args := cmd.Argv[2], cmd.Argv[3:]
	f.mu.Lock()
	f.inflight++
	f.maxIn = max(f.maxIn, f.inflight)
	f.events = append(f.events, "start "+dir)
	var gate chan struct{}
	if args[0] == subFetch {
		gate = f.gates[dir]
	}
	f.mu.Unlock()
	f.entered <- dir
	if gate != nil {
		<-gate
		f.mu.Lock()
		delete(f.gates, dir)
		f.mu.Unlock()
	}
	f.mu.Lock()
	f.inflight--
	f.events = append(f.events, "end "+dir)
	f.mu.Unlock()
	return runtime.Result{}, f.reply[dir]
}

const subFetch = "fetch"

// clone makes a clone dir named name and a worktree of it; the worktree's .git file points into the clone.
func clone(t *testing.T, name string) (dir, tree string) {
	t.Helper()
	root := t.TempDir()
	dir, tree = filepath.Join(root, name), filepath.Join(root, name+"-wt")
	meta := filepath.Join(dir, ".git", "worktrees", "wt")
	for _, d := range []string{meta, tree} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+meta+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, tree
}

func gitCmd(dir string, args ...string) runtime.Cmd {
	return runtime.Cmd{Argv: append([]string{"git", "-C", dir}, args...), Timeout: runtime.GitNetTimeout}
}

func TestGitSerialisedPerClone(t *testing.T) {
	t.Run("SP-26_two_fetches_in_one_clone_run_one_after_the_other", func(t *testing.T) {
		f := newGitFake()
		p, wt := clone(t, "p")
		release := make(chan struct{})
		f.gates[p] = release
		r := runtime.SerialiseGit(f, clock.NewManual(time.Unix(0, 0)))
		done := make(chan error, 2)
		go func() { _, err := r.Run(t.Context(), gitCmd(p, subFetch, "origin", "main")); done <- err }()
		<-f.entered
		go func() { _, err := r.Run(t.Context(), gitCmd(wt, subFetch, "origin", "main")); done <- err }()
		close(release)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		want := []string{"start " + p, "end " + p, "start " + wt, "end " + wt}
		if got := strings.Join(f.events, ","); got != strings.Join(want, ",") {
			t.Errorf("events = %v, want %v (a worktree shares its clone's lock)", f.events, want)
		}
		if f.maxIn != 1 {
			t.Errorf("max concurrent = %d, want 1", f.maxIn)
		}
	})

	t.Run("SP-26_a_worktree_add_waits_for_a_fetch", func(t *testing.T) {
		f := newGitFake()
		p, _ := clone(t, "p")
		release := make(chan struct{})
		f.gates[p] = release
		r := runtime.SerialiseGit(f, clock.NewManual(time.Unix(0, 0)))
		done := make(chan error, 2)
		go func() { _, err := r.Run(t.Context(), gitCmd(p, subFetch, "origin")); done <- err }()
		<-f.entered
		go func() { _, err := r.Run(t.Context(), gitCmd(p, "-c", "a=b", "worktree", "add", "x")); done <- err }()
		close(release)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if f.maxIn != 1 {
			t.Errorf("max concurrent = %d, want 1", f.maxIn)
		}
	})

	t.Run("SP-27_different_projects_run_in_parallel", func(t *testing.T) {
		f := newGitFake()
		a, _ := clone(t, "a")
		b, _ := clone(t, "b")
		release := make(chan struct{})
		f.gates[a] = release
		r := runtime.SerialiseGit(f, clock.NewManual(time.Unix(0, 0)))
		done := make(chan error, 2)
		go func() { _, err := r.Run(t.Context(), gitCmd(a, subFetch, "origin")); done <- err }()
		<-f.entered
		go func() { _, err := r.Run(t.Context(), gitCmd(b, subFetch, "origin")); done <- err }()
		if got := <-f.entered; got != b {
			t.Fatalf("entered %s, want b while /a is held", got)
		}
		close(release)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("SP-26_a_read_only_git_call_does_not_wait", func(t *testing.T) {
		f := newGitFake()
		p, _ := clone(t, "p")
		release := make(chan struct{})
		f.gates[p] = release
		r := runtime.SerialiseGit(f, clock.NewManual(time.Unix(0, 0)))
		done := make(chan error, 1)
		go func() { _, err := r.Run(t.Context(), gitCmd(p, subFetch, "origin")); done <- err }()
		<-f.entered
		if _, err := r.Run(t.Context(), gitCmd(p, "status", "--porcelain")); err != nil {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})

	t.Run("SP-26_a_cancelled_waiter_returns_without_running", func(t *testing.T) {
		f := newGitFake()
		p, _ := clone(t, "p")
		release := make(chan struct{})
		f.gates[p] = release
		r := runtime.SerialiseGit(f, clock.NewManual(time.Unix(0, 0)))
		done := make(chan error, 1)
		go func() { _, err := r.Run(t.Context(), gitCmd(p, subFetch, "origin")); done <- err }()
		<-f.entered
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := r.Run(ctx, gitCmd(p, subFetch, "origin")); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if n := len(f.events); n != 2 {
			t.Errorf("events = %v, want only the first fetch", f.events)
		}
	})

	t.Run("SP-26_a_failed_call_frees_the_lock", func(t *testing.T) {
		f := newGitFake()
		p, _ := clone(t, "p")
		boom := errors.New("boom")
		f.reply[p] = boom
		r := runtime.SerialiseGit(f, clock.NewManual(time.Unix(0, 0)))
		for range 2 {
			if _, err := r.Run(t.Context(), gitCmd(p, subFetch, "origin")); !errors.Is(err, boom) {
				t.Fatalf("err = %v, want boom", err)
			}
			<-f.entered
		}
	})

	t.Run("SP-26_a_non_git_call_passes_through", func(t *testing.T) {
		var got []string
		r := runtime.SerialiseGit(runnerFunc(func(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
			got = c.Argv
			return runtime.Result{}, nil
		}), clock.NewManual(time.Unix(0, 0)))
		if _, err := r.Run(t.Context(), runtime.Cmd{Argv: []string{"gh", "pr", "list"}, Timeout: 1}); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(got) != "[gh pr list]" {
			t.Errorf("argv = %v", got)
		}
	})
}

type runnerFunc func(context.Context, runtime.Cmd) (runtime.Result, error)

func (f runnerFunc) Run(ctx context.Context, c runtime.Cmd) (runtime.Result, error) { return f(ctx, c) }

func TestRefLockError(t *testing.T) {
	lock := &runtime.ExitError{Argv: []string{"git", "fetch"}, Code: 1,
		StderrTail: "error: cannot lock ref 'refs/remotes/origin/main': is at a but expected b"}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"SP-28_cannot_lock_ref", fmt.Errorf("worktree: %w", lock), true},
		{"SP-28_unable_to_create_lock_file", &runtime.ExitError{StderrTail: "fatal: Unable to create '/x/.git/index.lock': File exists."}, true},
		{"SP-28_other_exit", &runtime.ExitError{StderrTail: "fatal: not a git repository"}, false},
		{"SP-28_not_an_exit_error", errors.New("cannot lock ref"), false},
		{"SP-28_nil", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runtime.IsRefLockError(tc.err); got != tc.want {
				t.Errorf("IsRefLockError = %v, want %v", got, tc.want)
			}
		})
	}
}

// lockFake fails the first fails calls with a ref-lock error and counts the calls.
type lockFake struct {
	mu    sync.Mutex
	calls int
	fails int
	err   error
	ran   chan struct{}
}

func (f *lockFake) Run(context.Context, runtime.Cmd) (runtime.Result, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.mu.Unlock()
	f.ran <- struct{}{}
	if n <= f.fails {
		return runtime.Result{}, f.err
	}
	return runtime.Result{}, nil
}

func TestGitRefLockRetry(t *testing.T) {
	lockErr := &runtime.ExitError{Argv: []string{"git", "fetch"}, Code: 1,
		StderrTail: "error: cannot lock ref 'refs/remotes/origin/main': is at a but expected b"}

	t.Run("SP-34_a_lock_error_once_is_retried_after_the_delay_and_succeeds", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		f := &lockFake{fails: 1, err: lockErr, ran: make(chan struct{}, 8)}
		p, _ := clone(t, "p")
		done := make(chan error, 1)
		go func() {
			_, err := runtime.SerialiseGit(f, clk).Run(t.Context(), gitCmd(p, subFetch, "origin"))
			done <- err
		}()
		<-f.ran
		for clk.Pending() == 0 {
			select {
			case err := <-done:
				t.Fatalf("returned %v before the retry delay", err)
			default:
			}
			goruntime.Gosched()
		}
		clk.Advance(runtime.GitLockRetryDelay)
		<-f.ran
		if err := <-done; err != nil {
			t.Fatalf("err = %v, want success on the retry", err)
		}
	})

	t.Run("SP-34_a_persistent_lock_error_surfaces_after_the_bound", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		f := &lockFake{fails: 100, err: lockErr, ran: make(chan struct{}, 16)}
		p, _ := clone(t, "p")
		done := make(chan error, 1)
		go func() {
			_, err := runtime.SerialiseGit(f, clk).Run(t.Context(), gitCmd(p, subFetch, "origin"))
			done <- err
		}()
		for range runtime.GitLockRetries {
			<-f.ran
			for clk.Pending() == 0 {
				goruntime.Gosched()
			}
			clk.Advance(runtime.GitLockRetryDelay)
		}
		<-f.ran
		err := <-done
		if !runtime.IsRefLockError(err) || !strings.Contains(err.Error(), "cannot lock ref") {
			t.Fatalf("err = %v, want the lock error with its text", err)
		}
		if f.calls != runtime.GitLockRetries+1 {
			t.Errorf("calls = %d, want %d", f.calls, runtime.GitLockRetries+1)
		}
	})

	t.Run("SP-34_another_error_is_not_retried", func(t *testing.T) {
		boom := &runtime.ExitError{StderrTail: "fatal: not a git repository"}
		f := &lockFake{fails: 100, err: boom, ran: make(chan struct{}, 4)}
		p, _ := clone(t, "p")
		_, err := runtime.SerialiseGit(f, clock.NewManual(time.Unix(0, 0))).Run(t.Context(), gitCmd(p, subFetch, "origin"))
		if !errors.Is(err, boom) || f.calls != 1 {
			t.Errorf("err = %v calls = %d, want boom after one call", err, f.calls)
		}
	})

	t.Run("SP-34_a_waiting_retry_frees_the_lock_and_honours_ctx", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		f := &lockFake{fails: 100, err: lockErr, ran: make(chan struct{}, 16)}
		p, _ := clone(t, "p")
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { _, err := runtime.SerialiseGit(f, clk).Run(ctx, gitCmd(p, subFetch, "origin")); done <- err }()
		<-f.ran
		for clk.Pending() == 0 {
			goruntime.Gosched()
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}
