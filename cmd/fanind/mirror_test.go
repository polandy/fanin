package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
)

const (
	mirrorRepo = "acme/widget"
	mirrorHead = "abc123"
	mirrorCmd  = "make ci"
)

var errGitDown = errors.New("git down")

// mirrorFake answers each command by its first git subcommand or the shell, and records every argv.
type mirrorFake struct {
	calls   [][]string
	failOn  string
	err     error
	outcome error
	out     string
}

func (m *mirrorFake) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	m.calls = append(m.calls, cmd.Argv)
	line := strings.Join(cmd.Argv, " ")
	if m.failOn != "" && strings.Contains(line, m.failOn) {
		return runtime.Result{}, m.err
	}
	if cmd.Argv[0] == "sh" {
		return runtime.Result{Stdout: []byte(m.out)}, m.outcome
	}
	return runtime.Result{}, nil
}

func mirrorProject() config.Project {
	return config.Project{Name: "alpha", Path: "/w/widget", Quality: &config.Quality{Mirror: mirrorCmd},
		PushVerifyTimeout: config.Duration(time.Minute)}
}

// see SCENARIOS GT-11, GT-12
func TestMirrorRuns(t *testing.T) {
	run := func(m *mirrorFake) (passed bool, log string, err error) {
		mr := newMirrorRuns(m, slog.Default()).For(mirrorProject())
		res, err := mr.Run(context.Background(), mirrorRepo, 7, mirrorHead)
		return res.Passed, res.Log, err
	}
	t.Run("GT-11_the_mirror_runs_on_the_fetched_head_in_a_throwaway_worktree", func(t *testing.T) {
		m := &mirrorFake{}
		passed, _, err := run(m)
		if err != nil || !passed {
			t.Fatalf("Run = %t, %v, want a pass", passed, err)
		}
		var got []string
		for _, c := range m.calls {
			got = append(got, strings.Join(c, " "))
		}
		want := []string{
			"git -C /w/widget fetch --quiet origin refs/pull/7/head",
			"git -C /w/widget worktree add --detach --force /w/widget-mirror-7 abc123",
			"sh -c make ci",
			"git -C /w/widget worktree remove --force /w/widget-mirror-7",
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("commands (-want +got):\n%s", diff)
		}
	})
	t.Run("GT-11_a_red_mirror_is_a_failed_result_with_its_output", func(t *testing.T) {
		m := &mirrorFake{outcome: &runtime.ExitError{Argv: []string{"sh"}, Code: 2}, out: "FAIL internal/x"}
		passed, log, err := run(m)
		if err != nil || passed || log != "FAIL internal/x" {
			t.Fatalf("Run = %t, %q, %v, want a failed result with the output", passed, log, err)
		}
		if last := m.calls[len(m.calls)-1]; last[3] != gitWorktree || last[4] != "remove" {
			t.Errorf("last command = %v, want the worktree removed after a red mirror", last)
		}
	})
	t.Run("GT-11_the_same_head_runs_once", func(t *testing.T) {
		m := &mirrorFake{}
		mr := newMirrorRuns(m, slog.Default()).For(mirrorProject())
		for range 2 {
			if _, err := mr.Run(context.Background(), mirrorRepo, 7, mirrorHead); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(m.calls); n != 4 {
			t.Errorf("commands = %d, want 4 for one run of the mirror", n)
		}
	})
	t.Run("GT-11_a_moved_head_runs_again", func(t *testing.T) {
		m := &mirrorFake{}
		mr := newMirrorRuns(m, slog.Default()).For(mirrorProject())
		for _, head := range []string{mirrorHead, "def456"} {
			if _, err := mr.Run(context.Background(), mirrorRepo, 7, head); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(m.calls); n != 8 {
			t.Errorf("commands = %d, want 8 for two runs", n)
		}
	})
	t.Run("GT-12_a_failed_fetch_is_an_error_and_runs_no_mirror", func(t *testing.T) {
		m := &mirrorFake{failOn: gitFetch, err: errGitDown}
		_, _, err := run(m)
		if !errors.Is(err, errGitDown) {
			t.Fatalf("Run err = %v, want the fetch error", err)
		}
		if len(m.calls) != 1 {
			t.Errorf("commands = %v, want only the fetch", m.calls)
		}
	})
	t.Run("GT-12_a_failed_checkout_is_an_error", func(t *testing.T) {
		m := &mirrorFake{failOn: "worktree add", err: errGitDown}
		if _, _, err := run(m); !errors.Is(err, errGitDown) {
			t.Fatalf("Run err = %v, want the checkout error", err)
		}
	})
	t.Run("GT-12_a_timeout_is_an_error_not_a_red", func(t *testing.T) {
		m := &mirrorFake{outcome: &runtime.TimeoutError{}}
		passed, _, err := run(m)
		if !errors.Is(err, runtime.ErrTimeout) || passed {
			t.Fatalf("Run = %t, %v, want an error wrapping ErrTimeout", passed, err)
		}
	})
	t.Run("GT-12_an_error_is_not_cached", func(t *testing.T) {
		m := &mirrorFake{failOn: gitFetch, err: errGitDown}
		mr := newMirrorRuns(m, slog.Default()).For(mirrorProject())
		for range 2 {
			if _, err := mr.Run(context.Background(), mirrorRepo, 7, mirrorHead); err == nil {
				t.Fatal("Run err = nil, want the fetch error")
			}
		}
		if len(m.calls) != 2 {
			t.Errorf("commands = %d, want a fetch per attempt", len(m.calls))
		}
	})
	t.Run("GT-12_a_project_without_a_mirror_has_none", func(t *testing.T) {
		p := mirrorProject()
		p.Quality = nil
		if got := newMirrorRuns(&mirrorFake{}, slog.Default()).For(p); got != nil {
			t.Errorf("For = %v, want nil", got)
		}
	})
}
