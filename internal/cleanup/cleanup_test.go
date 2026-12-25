package cleanup

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	repoPath = "/srv/alpha"
	branch   = "fix/x"
	taskID   = model.TaskID("a1")
)

var errBoom = errors.New("boom")

type fakeForge struct {
	head      string
	headErr   error
	deleteErr error
	deleted   []string
}

func (f *fakeForge) HeadBranch(context.Context, config.Project, int) (string, error) {
	return f.head, f.headErr
}

func (f *fakeForge) DeleteBranch(_ context.Context, _ config.Project, b string) error {
	f.deleted = append(f.deleted, b)
	return f.deleteErr
}

// fakeReleaser records the tasks whose resources it was asked to release.
type fakeReleaser struct {
	tasks []model.TaskID
	err   error
}

func (f *fakeReleaser) ReleaseTask(_ context.Context, _ config.Project, task model.TaskID) error {
	f.tasks = append(f.tasks, task)
	return f.err
}

func git(args ...string) []string { return append([]string{"git", "-C", repoPath}, args...) }

func TestCleanup(t *testing.T) {
	p := config.Project{Name: "alpha", Path: repoPath}
	prune := git("remote", "prune", "origin")
	ok := testutil.Reply{}

	tests := []struct {
		name         string
		forge        fakeForge
		rel          fakeReleaser
		prune        *testutil.Reply
		wantDeleted  bool
		wantReleased bool
		wantErr      error
	}{
		{name: "MG-7_deletes_the_remote_branch_and_releases_the_task_resources", forge: fakeForge{head: branch},
			prune: &ok, wantDeleted: true, wantReleased: true},
		{name: "MG-7_remote_branch_already_gone_is_fine",
			forge: fakeForge{head: branch, deleteErr: forge.ErrNotFound}, prune: &ok, wantDeleted: true,
			wantReleased: true},
		{name: "MG-7_a_kept_worktree_is_reported_and_the_prune_still_runs", forge: fakeForge{head: branch},
			rel: fakeReleaser{err: errBoom}, prune: &ok, wantDeleted: true, wantReleased: true,
			wantErr: ErrStepFailed},
		{name: "MG-7_a_failed_remote_delete_does_not_stop_the_release", forge: fakeForge{head: branch, deleteErr: errBoom},
			prune: &ok, wantDeleted: true, wantReleased: true, wantErr: errBoom},
		{name: "MG-7_an_unreadable_head_branch_cleans_nothing", forge: fakeForge{headErr: errBoom}, wantErr: errBoom},
		{name: "MG-7_a_failed_remote_prune_is_reported", forge: fakeForge{head: branch},
			prune: &testutil.Reply{ExitCode: 128, Stderr: "no remote"}, wantDeleted: true, wantReleased: true,
			wantErr: ErrStepFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			if tc.prune != nil {
				r.Expect(prune, *tc.prune)
			}
			f, rel := tc.forge, tc.rel
			err := New(r, &f, &rel).Cleanup(t.Context(), p, taskID, 42)
			if tc.wantErr == nil && err != nil {
				t.Errorf("Cleanup = %v, want nil", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("Cleanup = %v, want %v", err, tc.wantErr)
			}
			if got := len(f.deleted) == 1; got != tc.wantDeleted {
				t.Errorf("deleted = %v, want deleted=%v", f.deleted, tc.wantDeleted)
			}
			if got := len(rel.tasks) == 1 && rel.tasks[0] == taskID; got != tc.wantReleased {
				t.Errorf("released = %v, want released=%v", rel.tasks, tc.wantReleased)
			}
			r.Done()
		})
	}
}

// TestCleanupKeepsAssetsBranches covers SCENARIOS AF-10: a merged PR's cleanup deletes its head branch only, never
// the assets branch that hosts the images of its PR body.
func TestCleanupKeepsAssetsBranches(t *testing.T) {
	t.Run("AF-10_only_the_head_branch_is_deleted", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git("remote", "prune", "origin"), testutil.Reply{})
		f := fakeForge{head: branch}
		if err := New(r, &f, &fakeReleaser{}).Cleanup(t.Context(), config.Project{Name: "alpha", Path: repoPath}, taskID, 42); err != nil {
			t.Fatalf("Cleanup = %v", err)
		}
		if len(f.deleted) != 1 || f.deleted[0] != branch {
			t.Errorf("deleted = %v, want only the head branch %s and no assets/pr-42-* branch", f.deleted, branch)
		}
	})
}

// TestCleanupMirrorRef covers SCENARIOS RH-26: the mirror's copy of the merged branch goes too, also when an earlier step
// failed.
func TestCleanupMirrorRef(t *testing.T) {
	const mirror, prefix = "/srv/mirrors/alpha.git", "refs/x/"
	for name, tc := range map[string]struct {
		rel     fakeReleaser
		reply   testutil.Reply
		wantErr error
	}{
		"RH-26_the_ref_is_deleted":                {},
		"RH-26_a_kept_worktree_does_not_keep_it":  {rel: fakeReleaser{err: errBoom}, wantErr: errBoom},
		"RH-26_a_failed_delete_of_it_is_an_error": {reply: testutil.Reply{ExitCode: 128}, wantErr: ErrStepFailed},
	} {
		t.Run(name, func(t *testing.T) {
			r, here := testutil.NewRecordingRunner(t), testutil.NewRecordingRunner(t)
			r.Expect(git("remote", "prune", "origin"), testutil.Reply{})
			here.Expect([]string{"git", "-C", mirror, "update-ref", "-d", prefix + branch}, tc.reply)
			f := fakeForge{head: branch}
			c := New(r, &f, &tc.rel)
			c.Mirror = &Mirror{Runner: here, Dir: mirror, Prefix: prefix}
			err := c.Cleanup(t.Context(), config.Project{Name: "alpha", Path: repoPath}, taskID, 42)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Errorf("Cleanup = %v, want %v", err, tc.wantErr)
			}
			r.Done()
			here.Done()
		})
	}
}
