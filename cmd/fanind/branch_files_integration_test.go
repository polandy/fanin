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

// holderRepo has holderBranch, never pushed, checked out with commits of "first" and "shared"; origin's base changed
// "shared" too.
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
	origin := t.TempDir()
	r.git("init", "-q", "--bare", "-b", "main", origin)
	r.git("remote", "add", "origin", origin)
	r.git("push", "-q", "origin", "main")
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

// see SCENARIOS SC-48
func TestBranchFilesOriginAheadSC48(t *testing.T) {
	read := func(t *testing.T, r baseRepo) ([]string, error) {
		return sched.GitBranchWork{Runner: exec.Runner{}}.BranchFiles(t.Context(), config.Project{Base: "main"}, r.dir,
			holderBranch)
	}
	// pushed is holderRepo with its branch on origin, and a second clone on that branch.
	pushed := func(t *testing.T) (baseRepo, baseRepo) {
		r := holderRepo(t)
		r.git("push", "-q", "origin", holderBranch)
		other := baseRepo{t: t, dir: t.TempDir()}
		other.git("clone", "-q", "-b", holderBranch, r.git("remote", "get-url", "origin"), ".")
		return r, other
	}
	for name, fetched := range map[string]bool{
		"SC-48_a_file_changed_only_on_origin_counts_without_a_fetch": false,
		"SC-48_a_file_changed_only_on_origin_counts_after_a_fetch":   true,
	} {
		t.Run(name, func(t *testing.T) {
			r, other := pushed(t)
			other.commit("ahead")
			other.git("push", "-q", "origin", holderBranch)
			if fetched {
				r.git("fetch", "-q", "origin")
			}
			tracked := r.git("rev-parse", "refs/remotes/origin/"+holderBranch)
			got, err := read(t, r)
			if d := cmp.Diff([]string{"ahead", "first", "shared"}, got); err != nil || d != "" {
				t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
			}
			if now := r.git("rev-parse", "refs/remotes/origin/"+holderBranch); now != tracked {
				t.Errorf("the read moved the holder's tracking ref from %s to %s", tracked, now)
			}
		})
	}
	t.Run("SC-48_a_local_commit_origin_lacks_counts_too", func(t *testing.T) {
		r, other := pushed(t)
		other.commit("ahead")
		other.git("push", "-q", "origin", holderBranch)
		r.commit("local")
		got, err := read(t, r)
		if d := cmp.Diff([]string{"ahead", "first", "local", "shared"}, got); err != nil || d != "" {
			t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
		}
	})
	t.Run("SC-48_a_pure_merge_of_the_base_on_origin_adds_nothing", func(t *testing.T) {
		r, other := pushed(t)
		other.git("checkout", "-q", "main")
		other.commit("base-only")
		other.git("push", "-q", "origin", "main")
		other.git("checkout", "-q", holderBranch)
		other.git("merge", "-q", "-X", "ours", "--no-edit", "main")
		other.git("push", "-q", "origin", holderBranch)
		got, err := read(t, r)
		if d := cmp.Diff([]string{"first", "shared"}, got); err != nil || d != "" {
			t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
		}
	})
	t.Run("SC-48_an_unreachable_origin_is_unreadable", func(t *testing.T) {
		r, _ := pushed(t)
		r.git("remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
		if got, err := read(t, r); err == nil {
			t.Errorf("BranchFiles = %q, want an error", got)
		}
	})
}
