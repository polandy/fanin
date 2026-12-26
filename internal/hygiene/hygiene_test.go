package hygiene_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	repo      = "acme/widget"
	checkout  = "/work/widget"
	tree      = "/work/widget-7-add-widget"
	branch    = "feat/7-add-widget"
	base      = "main"
	remoteBr  = "origin/main"
	remoteHd  = "origin/" + branch
	ownerTree = "/work/widget-9-continue"
	taskText  = "add the widget"
	// mergedHead is the merge commit the hygiene pushes.
	mergedHead = "5e6f"
	goodTitle  = "feat: add the widget"
)

var errBoom = errors.New("exit status 1")

type fakeTitles struct {
	set []string
	err error
}

func (f *fakeTitles) SetTitle(_ context.Context, _ string, _ int, title string) error {
	f.set = append(f.set, title)
	return f.err
}

func git(dir string, args ...string) []string { return append([]string{"git", "-C", dir}, args...) }

// expectClean scripts the read of a worktree nobody uses: nothing changed and no merge in progress.
func expectClean(r *testutil.RecordingRunner, dir string) {
	r.Expect(statusOf(dir), testutil.Reply{})
	r.Expect(mergeHeadOf(dir), testutil.Reply{ExitCode: 1})
}

func statusOf(dir string) []string {
	return git(dir, "--no-optional-locks", "status", "--porcelain", "--untracked-files=no")
}

func mergeHeadOf(dir string) []string { return git(dir, "rev-parse", "-q", "--verify", "MERGE_HEAD") }

func listing() testutil.Reply {
	return testutil.Reply{Stdout: "worktree " + checkout + "\nbranch refs/heads/main\n\nworktree " + tree +
		"\nbranch refs/heads/" + branch + "\n"}
}

func request(title string) hygiene.Request {
	return hygiene.Request{Project: config.Project{Name: "widget", Path: checkout, Base: base}, Repo: repo,
		TaskTitle: taskText, Head: forge.PR{Number: 7, Title: title, HeadBranch: branch}}
}

func TestConventionalTitle(t *testing.T) {
	for title, want := range map[string]bool{
		goodTitle:                     true,
		"fix(gate)!: stop the loop":   true,
		"docs: x":                     true,
		"Add the widget":              false,
		"feature: add the widget":     false,
		"feat:no space":               false,
		"feat: ":                      false,
		"":                            false,
		"WIP feat: add the widget":    false,
		"feat(): empty scope is none": false,
	} {
		t.Run(title, func(t *testing.T) {
			if got := hygiene.ConventionalTitle(title); got != want {
				t.Errorf("ConventionalTitle(%q) = %t, want %t", title, got, want)
			}
		})
	}
}

func TestRewrite(t *testing.T) {
	for _, tc := range []struct{ name, task, branch, want string }{
		{"PH-1_takes_the_type_of_the_branch", "add the widget", "fix/7-add", "fix: add the widget"},
		{"PH-1_defaults_to_feat", "add the widget", "odd-branch", goodTitle},
		{"PH-1_keeps_a_conventional_task_title", "docs: describe it", "feat/7-x", "docs: describe it"},
		{"PH-1_collapses_whitespace", "  add \n the   widget ", "feat/7-x", goodTitle},
		{"PH-1_falls_back_to_the_branch", "", "feat/7-add-widget", "feat: 7 add widget"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hygiene.Rewrite(tc.task, tc.branch); got != tc.want {
				t.Errorf("Rewrite = %q, want %q", got, tc.want)
			}
		})
	}
}

// origHead is the head Tidy reads before it merges.
const origHead = "orig\n"

// mergeCheck is the merge check Tidy runs before it pushes.
func mergeCheck() []string {
	return mergecheck.Argv(tree, mergecheck.All, "HEAD")
}

func TestTidy(t *testing.T) {
	ctx := context.Background()
	fetch := func(r *testutil.RecordingRunner) {
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), listing())
		r.Expect(git(tree, "fetch", "origin", base, branch), testutil.Reply{})
	}
	fetch2 := func(r *testutil.RecordingRunner) {
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), listing())
		r.Expect(git(tree, "fetch", "origin", base, branch), testutil.Reply{})
	}
	behind := func(r *testutil.RecordingRunner, n string) {
		r.Expect(git(tree, "rev-list", "--count", remoteHd+".."+remoteBr), testutil.Reply{Stdout: n + "\n"})
		if n != "0" {
			expectClean(r, tree)
		}
	}

	t.Run("PH-1_a_bad_title_is_rewritten_from_the_task_title", func(t *testing.T) {
		r, titles := testutil.NewRecordingRunner(t), &fakeTitles{}
		fetch(r)
		behind(r, "0")
		rep, err := hygiene.Tidy{Titles: titles, Runner: r}.Run(ctx, request("Add the widget"))
		r.Done()
		if err != nil || rep.Title != goodTitle || !rep.Changed() || len(titles.set) != 1 ||
			titles.set[0] != rep.Title {
			t.Fatalf("Run = %+v, %v; titles %q; want the title rewritten", rep, err, titles.set)
		}
	})

	t.Run("PH-1_a_conventional_title_and_a_current_branch_change_nothing", func(t *testing.T) {
		r, titles := testutil.NewRecordingRunner(t), &fakeTitles{}
		fetch(r)
		behind(r, "0")
		rep, err := hygiene.Tidy{Titles: titles, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || rep.Changed() || rep.Conflict || len(titles.set) != 0 {
			t.Fatalf("Run = %+v, %v; titles %q; want no change", rep, err, titles.set)
		}
	})

	for _, title := range []string{"build(deps): bump the vendor tree", "perf: speed up the gate", "style: format", "revert: feat: add the widget"} {
		t.Run("PH-1_a_valid_conventional_title_is_never_rewritten_"+title, func(t *testing.T) {
			r, titles := testutil.NewRecordingRunner(t), &fakeTitles{}
			fetch(r)
			behind(r, "0")
			rep, err := hygiene.Tidy{Titles: titles, Runner: r}.Run(ctx, request(title))
			r.Done()
			if err != nil || rep.Changed() || len(titles.set) != 0 {
				t.Fatalf("Run = %+v, %v; titles %q; want no SetTitle call", rep, err, titles.set)
			}
		})
	}

	t.Run("PH-1_a_title_the_forge_refuses_is_an_error", func(t *testing.T) {
		r, titles := testutil.NewRecordingRunner(t), &fakeTitles{err: errBoom}
		_, err := hygiene.Tidy{Titles: titles, Runner: r}.Run(ctx, request("Add the widget"))
		if !errors.Is(err, hygiene.ErrTitle) || !errors.Is(err, errBoom) {
			t.Fatalf("err = %v, want ErrTitle wrapping the forge error", err)
		}
	})

	t.Run("PH-2_a_branch_behind_its_base_gets_the_base_merged_and_pushed", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "3")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: mergedHead + "\n"})
		r.Expect(git(tree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || !rep.Merged || rep.Conflict || !rep.Changed() || rep.Commit != mergedHead {
			t.Fatalf("Run = %+v, %v; want the base merged and pushed as %s", rep, err, mergedHead)
		}
	})

	for _, tc := range []struct{ name, before, after, commit string }{
		{"a_base_merge_that_moves_HEAD_is_fanind's", origHead, mergedHead + "\n", mergedHead},
		{"an_unpushed_base_merge_of_the_worker_is_pushed_but_not_fanind's", mergedHead + "\n", mergedHead + "\n", ""},
	} {
		t.Run("MG-43_"+tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			fetch(r)
			behind(r, "3")
			r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: tc.before})
			r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
			r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: tc.before})
			r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
			r.Expect(mergeCheck(), testutil.Reply{})
			r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: tc.after})
			r.Expect(git(tree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{})
			rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
			r.Done()
			if err != nil || !rep.Merged || rep.Commit != tc.commit {
				t.Fatalf("Run = %+v, %v; want a push that names fanind's merge %q", rep, err, tc.commit)
			}
		})
	}

	t.Run("MG-43_a_HEAD_unreadable_before_the_base_merge_pushes_nothing", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "3")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{ExitCode: 128, Stderr: "fatal"})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if !errors.Is(err, hygiene.ErrGit) || rep.Merged {
			t.Fatalf("Run = %+v, %v; want ErrGit and no push", rep, err)
		}
	})

	t.Run("MG-43_a_merge_whose_commit_is_unreadable_is_not_pushed", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "3")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{ExitCode: 128, Stderr: "fatal"})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if !errors.Is(err, hygiene.ErrGit) || rep.Merged {
			t.Fatalf("Run = %+v, %v; want ErrGit and no merge reported", rep, err)
		}
	})

	t.Run("PH-3_a_conflicting_merge_is_aborted_and_left_to_the_worker", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{ExitCode: 1, Stderr: "CONFLICT"})
		r.Expect(git(tree, "rev-parse", "-q", "--verify", "MERGE_HEAD"), testutil.Reply{Stdout: "abc\n"})
		r.Expect(git(tree, "merge", "--abort"), testutil.Reply{})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || !rep.Conflict || rep.Merged || rep.Changed() {
			t.Fatalf("Run = %+v, %v; want a reported conflict and no push", rep, err)
		}
	})

	t.Run("PH-3_a_merge_that_fails_without_a_conflict_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{ExitCode: 128, Stderr: "unrelated histories"})
		expectClean(r, tree)
		_, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if !errors.Is(err, hygiene.ErrGit) {
			t.Fatalf("err = %v, want ErrGit", err)
		}
	})

	t.Run("PH-17_a_merge_with_conflict_markers_is_reset_and_never_pushed", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{ExitCode: 1, Stderr: "docs/ui.md:3:<<<<<<< HEAD"})
		r.Expect(git(tree, "reset", "--keep", strings.TrimSpace(origHead)), testutil.Reply{})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if !errors.Is(err, mergecheck.ErrBadMerge) || rep.Merged {
			t.Fatalf("Run = %+v, %v; want ErrBadMerge and no push", rep, err)
		}
	})

	t.Run("PH-17_a_check_that_cannot_run_is_an_error_not_a_pass", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{ExitCode: 2, Stderr: "not a work tree"})
		r.Expect(git(tree, "reset", "--keep", strings.TrimSpace(origHead)), testutil.Reply{})
		_, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if !errors.Is(err, mergecheck.ErrRun) {
			t.Fatalf("err = %v, want ErrRun", err)
		}
	})

	t.Run("PH-7_a_push_refused_again_after_the_retry_is_reported", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "2")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: mergedHead + "\n"})
		r.Expect(git(tree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{ExitCode: 1, Stderr: "rejected"})
		fetch2(r)
		behind(r, "2")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: mergedHead + "\n"})
		r.Expect(git(tree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{ExitCode: 1, Stderr: "rejected"})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if !errors.Is(err, hygiene.ErrPush) || rep.Merged {
			t.Fatalf("Run = %+v, %v; want ErrPush and no merge reported", rep, err)
		}
	})

	t.Run("PH-5_the_remote_head_is_merged_into_the_local_branch_before_the_base", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: mergedHead + "\n"})
		r.Expect(git(tree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || !rep.Merged {
			t.Fatalf("Run = %+v, %v; want the remote head merged first", rep, err)
		}
	})

	t.Run("PH-5_a_conflict_between_local_branch_and_remote_head_is_reported_unpushed", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{ExitCode: 1, Stderr: "CONFLICT"})
		r.Expect(git(tree, "rev-parse", "-q", "--verify", "MERGE_HEAD"), testutil.Reply{Stdout: "abc\n"})
		r.Expect(git(tree, "merge", "--abort"), testutil.Reply{})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || !rep.Conflict || rep.Merged {
			t.Fatalf("Run = %+v, %v; want a conflict and no push", rep, err)
		}
	})

	t.Run("PH-5_the_worktree_of_the_task_that_owns_the_pr_is_used", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), testutil.Reply{Stdout: "worktree " + checkout +
			"\nbranch refs/heads/main\n\nworktree " + tree + "\nbranch refs/heads/feat/3-old\n\nworktree " +
			ownerTree + "\nbranch refs/heads/" + branch + "\n"})
		r.Expect(git(ownerTree, "fetch", "origin", base, branch), testutil.Reply{})
		r.Expect(git(ownerTree, "rev-list", "--count", remoteHd+".."+remoteBr), testutil.Reply{Stdout: "1\n"})
		expectClean(r, ownerTree)
		r.Expect(git(ownerTree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(ownerTree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(ownerTree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(ownerTree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergecheck.Argv(ownerTree, mergecheck.All, "HEAD"), testutil.Reply{})
		r.Expect(git(ownerTree, "rev-parse", "HEAD"), testutil.Reply{Stdout: mergedHead + "\n"})
		r.Expect(git(ownerTree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{})
		req := request(goodTitle)
		req.TaskID = "widget-9"
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, req)
		r.Done()
		if err != nil || !rep.Merged {
			t.Fatalf("Run = %+v, %v; want the owner's worktree used", rep, err)
		}
	})

	t.Run("PH-5_an_owner_worktree_on_another_branch_is_never_pushed_as_the_pr_branch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), testutil.Reply{Stdout: "worktree " + checkout +
			"\nbranch refs/heads/main\n\nworktree " + tree + "\nbranch refs/heads/" + branch + "\n\nworktree " +
			ownerTree + "\nbranch refs/heads/feat/9-other\n"})
		r.Expect(git(tree, "fetch", "origin", base, branch), testutil.Reply{})
		r.Expect(git(tree, "rev-list", "--count", remoteHd+".."+remoteBr), testutil.Reply{Stdout: "0\n"})
		req := request(goodTitle)
		req.TaskID = "widget-9"
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, req)
		r.Done()
		if err != nil || rep.Changed() {
			t.Fatalf("Run = %+v, %v; want the branch's own worktree", rep, err)
		}
	})

	t.Run("PH-6_a_remote_head_that_contains_the_base_is_left_alone", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "0")
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || rep.Changed() {
			t.Fatalf("Run = %+v, %v; want no merge and no push", rep, err)
		}
	})

	t.Run("PH-7_a_rejected_push_fetches_again_and_retries_once", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: mergedHead + "\n"})
		r.Expect(git(tree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{ExitCode: 1, Stderr: "non-fast-forward"})
		fetch2(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: mergedHead + "\n"})
		r.Expect(git(tree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || !rep.Merged {
			t.Fatalf("Run = %+v, %v; want the retry to push", rep, err)
		}
	})

	t.Run("PH-7_a_retry_that_finds_the_base_already_in_the_remote_head_is_no_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "1")
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteBr), testutil.Reply{})
		r.Expect(mergeCheck(), testutil.Reply{})
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: mergedHead + "\n"})
		r.Expect(git(tree, "push", "origin", "HEAD:refs/heads/"+branch), testutil.Reply{ExitCode: 1, Stderr: "non-fast-forward"})
		fetch2(r)
		behind(r, "0")
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || rep.Changed() {
			t.Fatalf("Run = %+v, %v; want no error and no change", rep, err)
		}
	})

	t.Run("PH-2_a_branch_without_a_worktree_is_left_alone", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git(checkout, "worktree", "list", "--porcelain"),
			testutil.Reply{Stdout: "worktree " + checkout + "\nbranch refs/heads/main\n"})
		rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		r.Done()
		if err != nil || rep.Changed() {
			t.Fatalf("Run = %+v, %v; want no change", rep, err)
		}
	})

	t.Run("PH-2_a_fetch_that_fails_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), listing())
		r.Expect(git(tree, "fetch", "origin", base, branch), testutil.Reply{ExitCode: 128})
		_, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		if !errors.Is(err, hygiene.ErrGit) {
			t.Fatalf("err = %v, want ErrGit", err)
		}
	})

	t.Run("PH-2_an_unreadable_count_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		fetch(r)
		behind(r, "many")
		_, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(ctx, request(goodTitle))
		if !errors.Is(err, hygiene.ErrGit) {
			t.Fatalf("err = %v, want ErrGit", err)
		}
	})
}
