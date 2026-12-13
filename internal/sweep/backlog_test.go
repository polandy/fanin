package sweep

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

func TestBacklog(t *testing.T) {
	const repo = "/srv/alpha"
	p := config.Project{Name: testProject, Path: repo}
	git := func(dir string, args ...string) []string { return append([]string{"git", "-C", dir}, args...) }
	list := "worktree " + repo + "\nHEAD a\nbranch refs/heads/main\n\n" +
		"worktree /srv/alpha-1\nHEAD b\nbranch refs/heads/feat/1\n\n" +
		"worktree /srv/alpha-2\nHEAD c\nbranch refs/heads/feat/2\n\n" +
		"worktree /srv/alpha-3\nHEAD d\nbranch refs/heads/feat/3\n\n" +
		"worktree /srv/alpha-4\nHEAD e\ndetached\n\n"
	r := testutil.NewRecordingRunner(t)
	r.Expect(git(repo, "worktree", "list", "--porcelain"), testutil.Reply{Stdout: list})
	r.Expect(git("/srv/alpha-1", "merge-base", "--is-ancestor", "HEAD", "refs/remotes/origin/feat/1"), testutil.Reply{})
	r.Expect(git("/srv/alpha-2", "merge-base", "--is-ancestor", "HEAD", "refs/remotes/origin/feat/2"),
		testutil.Reply{ExitCode: 1})
	r.Expect(git("/srv/alpha-3", "merge-base", "--is-ancestor", "HEAD", "refs/remotes/origin/feat/3"),
		testutil.Reply{ExitCode: 128, Stderr: "bad object"})
	b := Backlog{Runner: r, StateOf: func(_ context.Context, _ config.Project, path string) (model.TaskState, bool,
		error) {
		if path == "/srv/alpha-1" {
			return model.TaskDone, true, nil
		}
		return "", false, nil
	}}
	got, err := b.List(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Project: testProject, Path: "/srv/alpha-1", Branch: "feat/1", State: string(model.TaskDone), Pushed: PushedYes},
		{Project: testProject, Path: "/srv/alpha-2", Branch: "feat/2", State: StateOrphan, Pushed: PushedNo},
		{Project: testProject, Path: "/srv/alpha-3", Branch: "feat/3", State: StateOrphan, Pushed: PushedUnknown},
		{Project: testProject, Path: "/srv/alpha-4", Branch: DetachedBranch, State: StateOrphan, Pushed: PushedUnknown},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("SW-5 entries (-want +got):\n%s", diff)
	}
}

func TestBacklogLeftovers(t *testing.T) {
	const repo = "/srv/alpha"
	dir := t.TempDir()
	for _, n := range []string{"alpha-1", "alpha-9-old", "other"} {
		if err := os.Mkdir(filepath.Join(dir, n), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	p := config.Project{Name: testProject, Path: repo, WorktreeDir: dir}
	list := "worktree " + repo + "\nHEAD a\nbranch refs/heads/main\n\n" +
		"worktree " + filepath.Join(dir, "alpha-1") + "\nHEAD b\ndetached\n\n"
	r := testutil.NewRecordingRunner(t)
	r.Expect([]string{"git", "-C", repo, "worktree", "list", "--porcelain"}, testutil.Reply{Stdout: list})
	b := Backlog{Runner: r, StateOf: func(context.Context, config.Project, string) (model.TaskState, bool, error) {
		return "", false, nil
	}}
	got, err := b.List(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Project: testProject, Path: filepath.Join(dir, "alpha-1"), Branch: DetachedBranch, State: StateOrphan,
			Pushed: PushedUnknown},
		{Project: testProject, Path: filepath.Join(dir, "alpha-9-old"), Branch: LeftoverBranch, State: StateOrphan,
			Pushed: PushedUnknown},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("SW-12 entries (-want +got):\n%s", diff)
	}
}
