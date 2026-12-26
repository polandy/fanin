//go:build integration && linux

package hygiene_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

const treeBranch = "feat/7-x"

func realGit(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{Argv: append([]string{"git", "-C", dir}, args...),
		Timeout: runtime.GitTimeout})
	return strings.TrimSpace(string(res.Stdout)), err
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := realGit(t, dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// snapshot is every file of dir with its content, plus the git state a merge, abort or reset would move.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{"HEAD": mustGit(t, dir, "rev-parse", "HEAD"),
		"index": mustGit(t, dir, "ls-files", "--stage")}
	out["MERGE_HEAD"], _ = realGit(t, dir, "rev-parse", "-q", "--verify", "MERGE_HEAD")
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// behindTree is a worktree on treeBranch whose base moved on; both sides changed clash.txt when conflict is set.
func behindTree(t *testing.T, conflict bool) (config.Project, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t")
	}
	root := t.TempDir()
	bare, repo, wt := filepath.Join(root, "origin.git"), filepath.Join(root, "alpha"), filepath.Join(root, "alpha-7-x")
	mustGit(t, root, "init", "-q", "--bare", "-b", "main", bare)
	mustGit(t, root, "init", "-q", "-b", "main", repo)
	mustGit(t, repo, "remote", "add", "origin", bare)
	commit := func(dir, name, text string) {
		write(t, dir, name, text)
		mustGit(t, dir, "add", name)
		mustGit(t, dir, "commit", "-q", "-m", "change "+name)
	}
	commit(repo, "clash.txt", "one\n")
	mustGit(t, repo, "worktree", "add", "-q", "-b", treeBranch, wt)
	mine := "mine.txt"
	if conflict {
		mine = "clash.txt"
	}
	commit(wt, mine, "branch\n")
	commit(repo, "clash.txt", "base\n")
	mustGit(t, repo, "push", "-q", "origin", "main", treeBranch)
	return config.Project{Name: "alpha", Path: repo, Base: "main"}, wt
}

func tidy(p config.Project) (hygiene.Report, error) {
	return hygiene.Tidy{Titles: &fakeTitles{}, Runner: exec.Runner{}}.Run(context.Background(), hygiene.Request{Project: p,
		Repo: repo, Head: forge.PR{Number: 7, Title: goodTitle, HeadBranch: treeBranch}})
}

// see SCENARIOS PH-21 to PH-23
func TestTidyRealGitTree(t *testing.T) {
	// The worker's merge conflicted; it resolved and staged the file and has not committed yet.
	t.Run("PH-23_the_workers_resolved_and_staged_merge_is_left_byte_for_byte", func(t *testing.T) {
		p, wt := behindTree(t, true)
		if _, err := realGit(t, wt, "merge", "origin/main"); err == nil {
			t.Fatal("merge passed, want a conflict")
		}
		write(t, wt, "clash.txt", "resolved\n")
		mustGit(t, wt, "add", "clash.txt")
		before := snapshot(t, wt)
		if before["MERGE_HEAD"] == "" {
			t.Fatal("no MERGE_HEAD, want the worker's merge open")
		}
		rep, err := tidy(p)
		if err != nil {
			t.Fatal(err)
		}
		want := hygiene.Report{InUse: &hygiene.InUse{Dir: wt, Files: []string{"clash.txt"}, Merging: true}}
		if diff := cmp.Diff(want, rep); diff != "" {
			t.Errorf("report (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(before, snapshot(t, wt)); diff != "" {
			t.Errorf("worktree changed (-before +after):\n%s", diff)
		}
	})

	t.Run("PH-22_an_unstaged_change_is_left_byte_for_byte", func(t *testing.T) {
		p, wt := behindTree(t, false)
		write(t, wt, "mine.txt", "half done\n")
		before := snapshot(t, wt)
		rep, err := tidy(p)
		if err != nil || rep.InUse == nil || rep.InUse.Merging {
			t.Fatalf("Run = %+v, %v; want the tree in use without a merge", rep, err)
		}
		if diff := cmp.Diff(before, snapshot(t, wt)); diff != "" {
			t.Errorf("worktree changed (-before +after):\n%s", diff)
		}
	})

	t.Run("PH-2_a_clean_tree_with_an_untracked_file_is_merged_and_pushed", func(t *testing.T) {
		p, wt := behindTree(t, false)
		write(t, wt, "shot.png", "scratch")
		rep, err := tidy(p)
		if err != nil || !rep.Merged {
			t.Fatalf("Run = %+v, %v; want the base merged", rep, err)
		}
		if head, pushed := mustGit(t, wt, "rev-parse", "HEAD"), mustGit(t, wt, "rev-parse", "origin/"+treeBranch); head != pushed {
			t.Errorf("remote head = %s, want the merge %s", pushed, head)
		}
	})

	t.Run("PH-3_a_conflict_of_its_own_merge_is_aborted", func(t *testing.T) {
		p, wt := behindTree(t, true)
		before := mustGit(t, wt, "rev-parse", "HEAD")
		rep, err := tidy(p)
		if err != nil || !rep.Conflict {
			t.Fatalf("Run = %+v, %v; want a conflict", rep, err)
		}
		after := snapshot(t, wt)
		if after["MERGE_HEAD"] != "" || after["HEAD"] != before || mustGit(t, wt, "status", "--porcelain") != "" {
			t.Errorf("HEAD %s, MERGE_HEAD %q; want the clean tree at %s", after["HEAD"], after["MERGE_HEAD"], before)
		}
	})
}
