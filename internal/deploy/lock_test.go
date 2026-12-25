package deploy

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/safego"
)

// The merge commits of the tasks A and B.
const (
	mergeA = "a1a1"
	mergeB = "b2b2"
)

// lockWaitClock is a manual clock that signals each armed wait for the lock.
type lockWaitClock struct {
	*clock.Manual
	waiting chan struct{}
}

// After arms the timer, then signals it.
func (c lockWaitClock) After(d time.Duration) <-chan time.Time {
	ch := c.Manual.After(d)
	c.waiting <- struct{}{}
	return ch
}

// manualLockClock replaces the package's lock clock for one test.
func manualLockClock(t *testing.T) lockWaitClock {
	t.Helper()
	c := lockWaitClock{Manual: clock.NewManual(deployedAt), waiting: make(chan struct{}, 1)}
	old := lockClock
	lockClock = c
	t.Cleanup(func() { lockClock = old })
	return c
}

// goResult runs fn through safego.Go and returns the channel its result arrives on.
func goResult(t *testing.T, fn func() error) <-chan error {
	t.Helper()
	res := make(chan error, 1)
	safego.Go(t.Context(), slog.New(slog.DiscardHandler), func(context.Context) { res <- fn() })
	return res
}

// wantRecord compares the record in dir with want.
func wantRecord(t *testing.T, dir string, want State) {
	t.Helper()
	got, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("record (-want +got):\n%s", diff)
	}
}

// see SCENARIOS DP-21: a merge recorded while a deploy is being recorded stays pending.
func TestDP_21_AMergeRecordedWhileADeployIsBeingRecordedStaysPending(t *testing.T) {
	clk := manualLockClock(t)
	dir := t.TempDir()
	if err := MarkMerged(dir, mergeA, "A"); err != nil {
		t.Fatal(err)
	}

	asked, release := make(chan struct{}), make(chan struct{})
	deployed := goResult(t, func() error {
		return MarkDeployed(dir, mergeA, deployedAt, func(string) (bool, error) {
			close(asked)
			<-release
			return true, nil
		})
	})
	<-asked
	merged := goResult(t, func() error { return MarkMerged(dir, mergeB, "B") })
	waited := false
	select {
	case <-clk.waiting:
		waited = true
	case err := <-merged:
		t.Errorf("MarkMerged returned %v while the deploy was being recorded, want it to wait", err)
	}
	close(release)
	if err := <-deployed; err != nil {
		t.Fatal(err)
	}
	if waited {
		clk.Advance(lockRetry)
		if err := <-merged; err != nil {
			t.Fatal(err)
		}
	}
	wantRecord(t, dir, State{
		Merged: mergeB, Deployed: mergeA, DeployedAt: deployedAt, Pending: []Pending{{Task: "B", Commit: mergeB}},
	})
}

// see SCENARIOS DP-22: two merges recorded together are both pending.
func TestDP_22_TwoMergesRecordedTogetherAreBothPending(t *testing.T) {
	clk := manualLockClock(t)
	dir := t.TempDir()
	start := make(chan struct{})
	merge := func(commit, task string) <-chan error {
		return goResult(t, func() error {
			<-start
			return MarkMerged(dir, commit, task)
		})
	}
	a, b := merge(mergeA, "A"), merge(mergeB, "B")
	close(start)

	// The lock's holder never waits, so the first result needs no clock and at most one wait is left after it.
	second := b
	select {
	case err := <-a:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-b:
		if err != nil {
			t.Fatal(err)
		}
		second = a
	}
	var err error
	select {
	case <-clk.waiting:
		clk.Advance(lockRetry)
		err = <-second
	case err = <-second:
	}
	if err != nil {
		t.Fatal(err)
	}

	got, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	commits := map[string]string{}
	for _, p := range got.Pending {
		commits[p.Task] = p.Commit
	}
	if diff := cmp.Diff(map[string]string{"A": mergeA, "B": mergeB}, commits); diff != "" {
		t.Fatalf("pending (-want +got):\n%s", diff)
	}
}

// see SCENARIOS DP-23: a lock held past the limit gives ErrLocked and changes nothing.
func TestDP_23_ALockHeldPastTheLimitGivesErrLockedAndChangesNothing(t *testing.T) {
	covered := func(string) (bool, error) { return true, nil }
	for name, mark := range map[string]func(dir string) error{
		"mark":          func(dir string) error { return Mark(dir, mergeB, false, deployedAt) },
		"mark_merged":   func(dir string) error { return MarkMerged(dir, mergeB, "B") },
		"mark_deployed": func(dir string) error { return MarkDeployed(dir, mergeB, deployedAt, covered) },
	} {
		t.Run(name, func(t *testing.T) {
			clk := manualLockClock(t)
			dir := t.TempDir()
			if err := MarkMerged(dir, mergeA, "A"); err != nil {
				t.Fatal(err)
			}
			before := State{Merged: mergeA, Pending: []Pending{{Task: "A", Commit: mergeA}}}

			err := withLock(dir, func() error {
				res := goResult(t, func() error { return mark(dir) })
				for {
					select {
					case <-clk.waiting:
						clk.Advance(lockRetry)
					case err := <-res:
						return err
					}
				}
			})
			if !errors.Is(err, ErrLocked) {
				t.Fatalf("err = %v, want ErrLocked", err)
			}
			want := "deploy record " + Path(dir) + " is locked by another fanin for 30 s; run the command again"
			if err.Error() != want {
				t.Errorf("message = %q, want %q", err, want)
			}
			if got := clk.Now().Sub(deployedAt); got != lockLimit {
				t.Errorf("waited %s, want %s", got, lockLimit)
			}
			wantRecord(t, dir, before)

			if err := mark(dir); err != nil {
				t.Fatalf("after the release: %v", err)
			}
		})
	}
}

// see SCENARIOS DP-24: a state directory that cannot hold the lock file is an error naming it.
func TestDP_24_AStateDirectoryThatCannotHoldTheLockFileIsAnErrorNamingIt(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, dir string){
		"state_dir_is_a_file": func(t *testing.T, dir string) {
			if err := os.WriteFile(dir, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"lock_file_is_a_directory": func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, LockFileName), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "state")
			prepare(t, dir)
			err := MarkMerged(dir, mergeA, "A")
			if err == nil || errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), dir) {
				t.Fatalf("err = %v, want an error that names %s and is not ErrLocked", err, dir)
			}
			if _, err := os.Stat(Path(dir)); err == nil {
				t.Error("a record was written without the lock")
			}
		})
	}
}

// see SCENARIOS DP-21: the lock file is private to the owner.
func TestDP_21_LockFileMode(t *testing.T) {
	dir := t.TempDir()
	if err := MarkMerged(dir, mergeA, "A"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want 600", got)
	}
}
