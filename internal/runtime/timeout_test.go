package runtime_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/herdr"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
)

const git = "git"

var epoch = time.Unix(1_700_000_000, 0)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// hangThenFire runs call, waits until the scripted call hangs, then advances the clock by d and returns call's error.
func hangThenFire(t *testing.T, r *testutil.RecordingRunner, clk *clock.Manual, d time.Duration, call func(context.Context) error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call(context.Background()) }()
	<-r.Hung()
	clk.Advance(d)
	return <-done
}

func TestCmdWithoutTimeoutIsRefused(t *testing.T) {
	t.Run("FP-8_a_command_without_a_timeout_is_refused_before_it_runs", func(t *testing.T) {
		for _, d := range []time.Duration{0, -time.Second} {
			err := runtime.Cmd{Argv: []string{git, "status"}, Timeout: d}.Validate()
			if !errors.Is(err, runtime.ErrNoTimeout) {
				t.Errorf("Validate(timeout %s) = %v, want ErrNoTimeout", d, err)
			}
		}
		r := testutil.NewRecordingRunner(t)
		_, err := runtime.Timed(r, clock.NewManual(epoch), quiet).Run(context.Background(), runtime.Cmd{Argv: []string{git}})
		if !errors.Is(err, runtime.ErrNoTimeout) || len(r.Calls()) != 0 {
			t.Errorf("Run = %v after %d calls, want ErrNoTimeout and no call", err, len(r.Calls()))
		}
	})
}

func TestEveryCallKindHasALimit(t *testing.T) {
	t.Run("FP-8_git_limits_split_local_from_remote", func(t *testing.T) {
		for args, want := range map[string]time.Duration{"status": runtime.GitTimeout, subFetch: runtime.GitNetTimeout, "push": runtime.GitNetTimeout} {
			if got := runtime.GitLimit("-C", "/w", args); got != want {
				t.Errorf("GitLimit(%s) = %s, want %s", args, got, want)
			}
		}
	})
}

func TestHangingCallsTimeOut(t *testing.T) {
	proj := config.Project{Name: "alpha", Path: "/srv/alpha"}
	cases := []struct {
		name  string
		argv  []string
		limit time.Duration
		call  func(rt runtime.Runner) func(context.Context) error
		// before scripts the calls that answer ahead of the hanging one.
		before func(rec *testutil.RecordingRunner)
	}{
		{"forge", []string{"gh", "run", "watch", "5", "--repo", "o/r", "--exit-status"}, github.WatchRunTimeout,
			func(rt runtime.Runner) func(context.Context) error {
				return func(ctx context.Context) error {
					return github.New(rt, clock.NewManual(epoch), quiet).WatchRun(ctx, "o/r", 5)
				}
			}, nil},
		{git, []string{git, "-C", proj.Path, "log", "--format=%h %s", "refs/heads/feat/a", "--not", "--remotes", "--"}, runtime.GitTimeout,
			func(rt runtime.Runner) func(context.Context) error {
				return func(ctx context.Context) error {
					_, err := sched.GitUnpushed{Runner: rt}.Unpushed(ctx, proj, "feat/a")
					return err
				}
			}, nil},
		{"pane", []string{herdr.Program, "pane", "close", "p1"}, runtime.PaneTimeout,
			func(rt runtime.Runner) func(context.Context) error {
				return func(ctx context.Context) error {
					return herdr.New(rt, clock.NewManual(epoch), quiet, herdr.DefaultConfig()).Stop(ctx, runtime.RunHandle{Agent: "a", Pane: "p1"})
				}
			},
			func(rec *testutil.RecordingRunner) {
				rec.Expect([]string{herdr.Program, "agent", "get", "a"},
					testutil.Reply{Stdout: `{"result":{"agent":{"agent_status":"working","pane_id":"p1"}}}`})
			}},
	}
	for _, tc := range cases {
		t.Run("FP-9_a_hanging_"+tc.name+"_call_is_killed_at_its_limit_and_fails_the_step", func(t *testing.T) {
			rec := testutil.NewRecordingRunner(t)
			if tc.before != nil {
				tc.before(rec)
			}
			rec.Expect(tc.argv, testutil.Reply{Hang: true})
			clk := clock.NewManual(epoch)
			err := hangThenFire(t, rec, clk, tc.limit, tc.call(runtime.Timed(rec, clk, quiet)))
			var te *runtime.TimeoutError
			if !errors.Is(err, runtime.ErrTimeout) || !errors.As(err, &te) || te.Timeout != tc.limit {
				t.Fatalf("err = %v, want a TimeoutError of %s", err, tc.limit)
			}
			if calls := rec.Calls(); len(calls) == 0 || !slices.Equal(calls[len(calls)-1].Argv, tc.argv) ||
				calls[len(calls)-1].Timeout != tc.limit {
				t.Errorf("calls = %+v, want the hanging one last with timeout %s and no retry", calls, tc.limit)
			}
			rec.Done()
		})
	}
}
