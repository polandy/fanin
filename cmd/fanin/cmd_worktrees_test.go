package main

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// TestWorktrees covers SCENARIOS SW-5: the list names path, branch, state and pushed, and deletes nothing.
func TestWorktrees(t *testing.T) {
	t.Run("SW-5_lists_each_linked_worktree_with_state_and_pushed", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect([]string{gitProgram, "-C", "/r/alpha", "worktree", "list", "--porcelain"}, testutil.Reply{Stdout: "" +
			"worktree /r/alpha\nHEAD a\nbranch refs/heads/main\n\n" +
			"worktree /r/alpha-old\nHEAD b\nbranch refs/heads/feat/old\n\n"})
		r.Expect([]string{gitProgram, "-C", "/r/alpha-old", "merge-base", "--is-ancestor", "HEAD",
			"refs/remotes/origin/feat/old"}, testutil.Reply{ExitCode: 1})
		prev := worktreesRunner
		worktreesRunner = r
		t.Cleanup(func() { worktreesRunner = prev })
		code, out, errOut := runArgs(t, defaultRegistry, nil, flagConfig, doctorConfig(t), "worktrees")
		if code != cli.ExitOK || errOut != "" {
			t.Fatalf("worktrees = %d %q\n%s", code, errOut, out)
		}
		for _, w := range []string{"PUSHED", "/r/alpha-old", "feat/old", "orphan", "no"} {
			if !strings.Contains(out, w) {
				t.Errorf("list lacks %q:\n%s", w, out)
			}
		}
		if strings.Contains(out, "refs/heads") {
			t.Errorf("list shows a raw ref:\n%s", out)
		}
	})
	t.Run("SW-5_without_the_config_directory_is_a_usage_error", func(t *testing.T) {
		code, _, _ := runArgs(t, defaultRegistry, nil, "worktrees")
		if code != cli.ExitUsage {
			t.Errorf("exit = %d, want usage", code)
		}
	})
}
