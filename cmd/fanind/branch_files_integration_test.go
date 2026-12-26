//go:build integration

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mirror"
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
		diff, err := sched.GitBranchWork{Runner: exec.Runner{}}.BranchFiles(t.Context(), config.Project{Base: "main"}, r.dir,
			holderBranch)
		return diff.Files, err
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
		diff, err := sched.GitBranchWork{Runner: exec.Runner{}}.BranchFiles(t.Context(), config.Project{Base: "main"}, r.dir,
			holderBranch)
		return diff.Files, err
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

// TestBranchFilesOnAWorkerHostSC49 reads a holder's branch in a worktree on the host through hostGit and a real mirror.
// see SCENARIOS SC-49
func TestBranchFilesOnAWorkerHostSC49(t *testing.T) {
	b := newRHBox(t, "https://tea.example.org", filepath.Join(t.TempDir(), "acme", rhProjectName+".git"), 7421)
	cfg, err := config.Load(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := cfg.Project(rhProjectName)
	if !ok {
		t.Fatal("no project " + rhProjectName)
	}
	runner := exec.Runner{}
	fg := &forges{runner: runner, mirrorDir: func(p config.Project) string {
		return mirror.Path(filepath.Join(b.dir, StateDir), cfg.HostOf(p), p.Name)
	}}
	fg.feed = newMirrorFeed(cfg, runner, fg.mirrorDir)
	if err := fg.feed.Feed(t.Context(), p, p.Base); err != nil {
		t.Fatal(err)
	}
	tree := b.clone() + "-b1"
	b.git(b.clone(), "worktree", "add", "-q", "-b", holderBranch, tree, "origin/main")
	owner := func(_ context.Context, dir string) (config.Project, bool, error) { return p, dir == tree, nil }
	work := sched.GitBranchWork{Runner: hostGit{local: runner, live: cfg, owner: owner, hosts: hostRunners(cfg, runner),
		delivery: pushDelivery(cfg, nil, fg)}}
	commit := func(dir, name string) {
		b.write(filepath.Join(dir, name), name+"\n", 0o600)
		b.git(dir, "add", "--", name)
		b.git(dir, "commit", "-q", "-m", name)
	}
	read := func(want ...string) {
		t.Helper()
		refs := func() string { return b.git(b.clone(), "for-each-ref") + b.git(fg.mirrorDir(p), "for-each-ref") }
		before := refs()
		got, err := work.BranchFiles(t.Context(), p, tree, holderBranch)
		if d := cmp.Diff(want, got.Files); err != nil || d != "" {
			t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
		}
		if d := cmp.Diff(before, refs()); d != "" {
			t.Errorf("the read moved refs (-before +after):\n%s", d)
		}
	}

	commit(tree, "first")
	read("first")

	if _, _, err := work.PushUnpushed(t.Context(), tree, holderBranch); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	b.git(b.dir, "clone", "-q", b.origin, other)
	commit(other, "base-only")
	b.git(other, "push", "-q", "origin", "main")
	b.git(other, "checkout", "-q", holderBranch)
	b.git(other, "merge", "-q", "--no-edit", "main")
	commit(other, "ahead")
	b.git(other, "push", "-q", "origin", holderBranch)
	commit(tree, "local")
	read("ahead", "first", "local")

	b.git(fg.mirrorDir(p), "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	if got, err := work.BranchFiles(t.Context(), p, tree, holderBranch); err == nil {
		t.Errorf("BranchFiles = %q with an unreachable origin, want an error", got)
	}
}
