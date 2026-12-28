//go:build integration

package verify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// gitTree is a fresh git worktree for the step scripts.
func gitTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := (exec.Runner{}).Run(t.Context(), runtime.Cmd{Argv: []string{"git", "init", "-q", dir},
		Timeout: time.Minute}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func killStep(t *testing.T, dir string, f stepFiles) error {
	t.Helper()
	_, err := (exec.Runner{}).Run(t.Context(), runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, killScript,
		hook.Shell, f.group, f.cancel}, Dir: dir, Timeout: time.Minute})
	return err
}

// TestStepKillScripts covers SCENARIOS VF-64, VF-66 with real processes: the kill ends exactly the step's process
// group, a step cancelled before it started never runs, and a finished step leaves no group file.
func TestStepKillScripts(t *testing.T) {
	t.Run("VF-64_the_kill_ends_the_step_and_its_children", func(t *testing.T) {
		dir := gitTree(t)
		fifo, child := filepath.Join(dir, "started"), filepath.Join(dir, "child")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		f := newStepFiles()
		step := "sleep 600 & echo $! > " + child + "; echo up > " + fifo + "; wait"
		done := make(chan error, 1)
		go func() {
			_, err := (exec.Runner{}).Run(context.Background(), runtime.Cmd{Argv: f.wrapped(step), Dir: dir,
				Timeout: 10 * time.Minute})
			done <- err
		}()
		if _, err := os.ReadFile(fifo); err != nil {
			t.Fatal(err)
		}
		if err := killStep(t, dir, f); err != nil {
			t.Fatalf("kill = %v", err)
		}
		var exit *runtime.ExitError
		if err := <-done; err == nil || errors.As(err, &exit) && exit.Code == 0 {
			t.Fatalf("step = %v, want it killed", err)
		}
		raw, err := os.ReadFile(child)
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil {
			t.Fatal(err)
		}
		res, _ := (exec.Runner{}).Run(t.Context(), runtime.Cmd{Argv: []string{"ps", "-o", "stat=", "-p",
			strconv.Itoa(pid)}, Timeout: time.Minute})
		if st := strings.TrimSpace(string(res.Stdout)); st != "" && !strings.HasPrefix(st, "Z") {
			t.Errorf("child %d of the killed step is %q, want gone", pid, st)
		}
	})

	t.Run("VF-64_a_step_cancelled_before_its_start_never_runs", func(t *testing.T) {
		dir := gitTree(t)
		f, ran := newStepFiles(), filepath.Join(dir, "ran")
		if err := killStep(t, dir, f); err != nil {
			t.Fatalf("kill = %v", err)
		}
		_, err := (exec.Runner{}).Run(t.Context(), runtime.Cmd{Argv: f.wrapped("touch " + ran), Dir: dir,
			Timeout: time.Minute})
		var exit *runtime.ExitError
		if !errors.As(err, &exit) || exit.Code != 125 {
			t.Errorf("step = %v, want exit 125", err)
		}
		if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the cancelled step ran: %v", err)
		}
	})

	t.Run("VF-66_a_refused_signal_with_a_process_of_the_step_left_fails", func(t *testing.T) {
		dir := gitTree(t)
		fifo := filepath.Join(dir, "started")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		f := newStepFiles()
		done := make(chan error, 1)
		go func() {
			_, err := (exec.Runner{}).Run(context.Background(), runtime.Cmd{Argv: f.wrapped("echo up > " + fifo +
				"; exec sleep 600"), Dir: dir, Timeout: 10 * time.Minute})
			done <- err
		}()
		if _, err := os.ReadFile(fifo); err != nil {
			t.Fatal(err)
		}
		refused := "kill() { return 1; }\n" + killScript
		_, err := (exec.Runner{}).Run(t.Context(), runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, refused,
			hook.Shell, f.group, f.cancel}, Dir: dir, Timeout: time.Minute})
		var exit *runtime.ExitError
		if !errors.As(err, &exit) || exit.Code == 0 {
			t.Errorf("kill with a refused signal = %v, want a non-zero exit", err)
		}
		if err := killStep(t, dir, f); err != nil {
			t.Fatalf("kill = %v", err)
		}
		if err := <-done; err == nil {
			t.Fatal("step = nil, want it killed")
		}
	})

	t.Run("VF-66_a_group_file_of_a_group_that_is_gone_ends_the_kill", func(t *testing.T) {
		dir := gitTree(t)
		f := newStepFiles()
		// the runner puts the command into a group of its own, which is gone once it returned
		res, err := (exec.Runner{}).Run(t.Context(), runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, "echo $$"},
			Timeout: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", f.group), res.Stdout, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := killStep(t, dir, f); err != nil {
			t.Errorf("kill = %v, want nil: no process of the step is left", err)
		}
		if _, err := os.Stat(filepath.Join(dir, ".git", f.group)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("group file left: %v", err)
		}
	})

	t.Run("VF-64_without_ps_the_kill_works_exactly_where_there_is_proc", func(t *testing.T) {
		_, statErr := os.Stat("/proc/self/stat")
		hasProc := statErr == nil
		dir, bin := gitTree(t), t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		env := []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
		started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
		for _, fifo := range []string{started, release} {
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		f := newStepFiles()
		done := make(chan error, 1)
		go func() {
			_, err := (exec.Runner{}).Run(context.Background(), runtime.Cmd{Argv: f.wrapped("echo up > " + started +
				"; read x < " + release), Dir: dir, Env: env, Timeout: 10 * time.Minute})
			done <- err
		}()
		if _, err := os.ReadFile(started); err != nil {
			t.Fatal(err)
		}
		_, killErr := (exec.Runner{}).Run(t.Context(), runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag,
			killScript, hook.Shell, f.group, f.cancel}, Dir: dir, Env: env, Timeout: time.Minute})
		if (killErr == nil) != hasProc {
			t.Fatalf("kill without ps = %v with /proc %v; want success exactly where there is /proc", killErr, hasProc)
		}
		if !hasProc {
			if err := os.WriteFile(release, []byte("go\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := <-done
		var exit *runtime.ExitError
		if killed := err != nil && (!errors.As(err, &exit) || exit.Code != 0); killed != hasProc {
			t.Fatalf("step = %v; want it killed exactly where there is /proc (%v)", err, hasProc)
		}
	})

	t.Run("VF-64_a_finished_step_keeps_its_exit_and_no_group_file", func(t *testing.T) {
		dir := gitTree(t)
		f := newStepFiles()
		_, err := (exec.Runner{}).Run(t.Context(), runtime.Cmd{Argv: f.wrapped("exit 3"), Dir: dir, Timeout: time.Minute})
		var exit *runtime.ExitError
		if !errors.As(err, &exit) || exit.Code != 3 {
			t.Errorf("step = %v, want exit 3", err)
		}
		if _, err := os.Stat(filepath.Join(dir, ".git", f.group)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("group file left: %v", err)
		}
	})
}
