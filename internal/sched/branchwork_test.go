package sched

import (
	"errors"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const treeA1 = "/r/alpha-a1"

func TestGitBranchWork(t *testing.T) {
	p := testConfig().Projects[0]
	git := func(args ...string) []string { return append([]string{"git", "-C", treeA1}, args...) }
	status := git("status", "--porcelain")

	t.Run("AW-36_uncommitted_work_is_committed_and_pushed_to_the_run_branch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{Stdout: " M parse.go\n?? parse_test.go\n"})
		r.Expect(git("add", "-A"), testutil.Reply{})
		r.Expect(git("commit", "--no-verify", "-m", "wip: run 1"), testutil.Reply{})
		r.Expect(git("rev-parse", "--short", "HEAD"), testutil.Reply{Stdout: "def5678\n"})
		r.Expect(git("push", "--no-verify", "origin", "HEAD:refs/heads/feat/a1"), testutil.Reply{})
		got, err := GitBranchWork{Runner: r}.Save(t.Context(), p, treeA1, "feat/a1", "wip: run 1")
		if err != nil || got != "def5678" {
			t.Errorf("Save = %q, %v; want def5678", got, err)
		}
	})

	t.Run("AW-36_a_clean_tree_commits_nothing", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{})
		got, err := GitBranchWork{Runner: r}.Save(t.Context(), p, treeA1, "feat/a1", "wip: run 1")
		if err != nil || got != "" {
			t.Errorf("Save = %q, %v; want nothing saved", got, err)
		}
	})

	t.Run("AW-36_a_failed_push_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{Stdout: " M parse.go\n"})
		r.Expect(git("add", "-A"), testutil.Reply{})
		r.Expect(git("commit", "--no-verify", "-m", "wip: run 1"), testutil.Reply{})
		r.Expect(git("rev-parse", "--short", "HEAD"), testutil.Reply{Stdout: "def5678\n"})
		r.Expect(git("push", "--no-verify", "origin", "HEAD:refs/heads/feat/a1"),
			testutil.Reply{ExitCode: 1, Stderr: "rejected"})
		var exit *runtime.ExitError
		if _, err := (GitBranchWork{Runner: r}).Save(t.Context(), p, treeA1, "feat/a1", "wip: run 1"); !errors.As(err,
			&exit) {
			t.Errorf("Save = %v, want the exit error", err)
		}
	})

	t.Run("AW-36_no_branch_is_ErrNoBranch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		if _, err := (GitBranchWork{Runner: r}).Save(t.Context(), p, treeA1, "", "wip"); !errors.Is(err, ErrNoBranch) {
			t.Errorf("Save = %v, want ErrNoBranch", err)
		}
	})

	t.Run("AW-35_the_log_lists_the_commits_and_the_diff_stat_against_the_base", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git("log", "--max-count="+strconv.Itoa(MaxHandoverCommits), "--format=%h %s",
			"origin/"+baseMain+"..HEAD", "--"), testutil.Reply{Stdout: "def5678 wip: run 1\nabc1234 parse the header\n"})
		r.Expect(git("diff", "--stat", "origin/"+baseMain+"...HEAD", "--"),
			testutil.Reply{Stdout: " parse.go | 3 ++-\n 1 file changed\n"})
		got, err := GitBranchWork{Runner: r}.Log(t.Context(), p, treeA1)
		if err != nil {
			t.Fatal(err)
		}
		want := BranchLog{Commits: []string{"def5678 wip: run 1", "abc1234 parse the header"},
			Stat: " parse.go | 3 ++-\n 1 file changed"}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("log (-want +got):\n%s", d)
		}
	})

	t.Run("AW-35_a_failed_log_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git("log", "--max-count="+strconv.Itoa(MaxHandoverCommits), "--format=%h %s",
			"origin/"+baseMain+"..HEAD", "--"), testutil.Reply{ExitCode: 128, Stderr: "bad revision"})
		var exit *runtime.ExitError
		if _, err := (GitBranchWork{Runner: r}).Log(t.Context(), p, treeA1); !errors.As(err, &exit) {
			t.Errorf("Log = %v, want the exit error", err)
		}
	})
}
