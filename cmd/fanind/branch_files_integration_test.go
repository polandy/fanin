//go:build integration

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
)

const holderBranch = "feat/b1"

// fails runs git and wants it to stop with a non-zero exit, as on a conflict.
func (r baseRepo) fails(args ...string) {
	r.t.Helper()
	_, err := exec.Runner{}.Run(r.t.Context(), runtime.Cmd{
		Argv: append([]string{"git", "-C", r.dir}, args...),
		Env: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"},
		Timeout: runtime.GitTimeout,
	})
	if err == nil {
		r.t.Fatalf("git %v passed, want it to stop on a conflict", args)
	}
}

// holderRepo has holderBranch checked out with commits of "first" and "shared"; origin's base changed "shared" too.
func holderRepo(t *testing.T) baseRepo {
	t.Helper()
	r := baseRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.commit("a")
	r.git("checkout", "-q", "-b", holderBranch)
	r.commit("first")
	r.commit("shared")
	r.git("checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(r.dir, "shared"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.git("add", "--", "shared")
	r.git("commit", "-q", "-m", "base")
	r.git("update-ref", "refs/remotes/origin/main", "HEAD")
	r.git("checkout", "-q", holderBranch)
	return r
}

// see SCENARIOS SC-47
func TestBranchFilesRealGitSC47(t *testing.T) {
	read := func(t *testing.T, r baseRepo) ([]string, error) {
		return sched.GitBranchWork{Runner: exec.Runner{}}.BranchFiles(t.Context(), config.Project{Base: "main"}, r.dir,
			holderBranch)
	}
	t.Run("SC-47_the_checked_out_branch_is_read", func(t *testing.T) {
		got, err := read(t, holderRepo(t))
		if d := cmp.Diff([]string{"first", "shared"}, got); err != nil || d != "" {
			t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
		}
	})
	for name, stop := range map[string]func(baseRepo){
		"SC-47_a_rebase_stopped_on_a_conflict_is_unreadable": func(r baseRepo) { r.fails("rebase", "origin/main") },
		"SC-47_a_rebase_left_for_the_branch_is_unreadable": func(r baseRepo) {
			r.fails("rebase", "origin/main")
			r.git("checkout", "-q", "-f", holderBranch)
		},
		"SC-47_a_merge_stopped_on_a_conflict_is_unreadable": func(r baseRepo) { r.fails("merge", "origin/main") },
		"SC-47_a_detached_head_is_unreadable":               func(r baseRepo) { r.git("checkout", "-q", "--detach", "origin/main") },
		"SC-47_another_branch_is_unreadable":                func(r baseRepo) { r.git("checkout", "-q", "main") },
	} {
		t.Run(name, func(t *testing.T) {
			r := holderRepo(t)
			stop(r)
			if got, err := read(t, r); err == nil {
				t.Errorf("BranchFiles = %q, want an error", got)
			}
		})
	}
}
