package worktree

import (
	"errors"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	hostName    = "builder"
	sha         = "aaa\n"
	rmFlag      = "-rf"
	testProgram = "test"
)

var remoteProject = config.Project{Name: project, Path: repoPath, Base: baseBranch, Host: hostName}

var errUnreachable = fmt.Errorf("%w: host builder: ssh could not connect", sshexec.ErrHostUnreachable)

func g(args ...string) []string { return append([]string{gitProgram, "-C", repoPath}, args...) }

func gIn(dir string, args ...string) []string {
	return append([]string{gitProgram, "-C", dir}, args...)
}

// runRemote runs call on a Maker whose host runner follows script; the local runner has no script, so any call that
// reaches it fails the test (RH-7).
func runRemote(t *testing.T, script []reapStep, call func(*Maker) error, wantErr error) {
	t.Helper()
	local := testutil.NewRecordingRunner(t)
	host := testutil.NewRecordingRunner(t)
	for _, s := range script {
		host.Expect(s.argv, s.reply)
	}
	m := NewHosted(local, func(h string) (runtime.Runner, error) {
		if h != hostName {
			return nil, fmt.Errorf("unknown host %s", h)
		}
		return host, nil
	})
	err := call(m)
	switch {
	case wantErr == nil && err != nil:
		t.Errorf("err = %v, want nil", err)
	case wantErr != nil && !errors.Is(err, wantErr):
		t.Errorf("err = %v, want %v", err, wantErr)
	}
	host.Done()
	local.Done()
}

func porcelain(path, br string) string {
	return "worktree " + path + "\nHEAD abc\nbranch refs/heads/" + br + "\n\n"
}

var (
	listCmd   = g("worktree", "list", "--porcelain")
	exit1     = testutil.Reply{ExitCode: 1}
	remoteWT  = Tree{Path: tree, Branch: branch}
	unreach   = testutil.Reply{Err: errUnreachable}
	emptyList = testutil.Reply{Stdout: porcelain(repoPath, baseBranch)}
)

func TestRemotePrepareRH7(t *testing.T) {
	adopt := Tree{Path: tree, Branch: branch, Adopt: true}
	tests := []struct {
		name   string
		tree   Tree
		script []reapStep
		want   error
	}{
		{name: "RH-7_a_new_worktree_is_added_from_the_fed_base_without_a_fetch", tree: remoteWT, script: []reapStep{
			{listCmd, emptyList},
			{g("show-ref", "--verify", "--quiet", headsRef+branch), exit1},
			{g("show-ref", "--verify", "--quiet", remoteRef+baseBranch), testutil.Reply{}},
			{g("worktree", "add", "-b", branch, tree, "origin/main"), testutil.Reply{}},
		}},
		{name: "RH-7_a_base_that_was_not_fed_is_ErrBaseMissing", tree: remoteWT, want: ErrBaseMissing, script: []reapStep{
			{listCmd, emptyList},
			{g("show-ref", "--verify", "--quiet", headsRef+branch), exit1},
			{g("show-ref", "--verify", "--quiet", remoteRef+baseBranch), exit1},
		}},
		{name: "RH-7_a_worktree_already_there_is_reused", tree: remoteWT, script: []reapStep{
			{listCmd, testutil.Reply{Stdout: porcelain(tree, branch)}},
		}},
		{name: "RH-7_a_path_with_another_branch_is_ErrInUse", tree: remoteWT, want: ErrInUse, script: []reapStep{
			{listCmd, testutil.Reply{Stdout: porcelain(tree, "other")}},
		}},
		{name: "RH-7_a_branch_checked_out_elsewhere_is_ErrInUse", tree: remoteWT, want: ErrInUse, script: []reapStep{
			{listCmd, testutil.Reply{Stdout: porcelain("/srv/elsewhere", branch)}},
		}},
		{name: "RH-7_a_local_branch_without_a_worktree_is_ErrBranchExists", tree: remoteWT, want: ErrBranchExists,
			script: []reapStep{
				{listCmd, emptyList},
				{g("show-ref", "--verify", "--quiet", headsRef+branch), testutil.Reply{}},
			}},
		{name: "RH-7_an_adopted_branch_is_checked_out_from_the_fed_ref", tree: adopt, script: []reapStep{
			{listCmd, emptyList},
			{g("show-ref", "--verify", "--quiet", headsRef+branch), exit1},
			{g("show-ref", "--verify", "--quiet", remoteRef+branch), testutil.Reply{}},
			{g("show-ref", "--verify", "--quiet", remoteRef+branch), testutil.Reply{}},
			{g("worktree", "add", "-b", branch, tree, "origin/"+branch), testutil.Reply{}},
		}},
		{name: "RH-7_an_adopted_branch_that_was_not_fed_is_ErrBranchMissing", tree: adopt, want: ErrBranchMissing,
			script: []reapStep{
				{listCmd, emptyList},
				{g("show-ref", "--verify", "--quiet", headsRef+branch), exit1},
				{g("show-ref", "--verify", "--quiet", remoteRef+branch), exit1},
			}},
		{name: "RH-7_a_local_branch_equal_to_the_fed_ref_is_adopted_without_a_fetch", tree: adopt, script: []reapStep{
			{listCmd, emptyList},
			{g("show-ref", "--verify", "--quiet", headsRef+branch), testutil.Reply{}},
			{g("show-ref", "--verify", "--quiet", remoteRef+branch), testutil.Reply{}},
			{g("rev-parse", "--verify", headsRef+branch), testutil.Reply{Stdout: sha}},
			{g("rev-parse", "--verify", remoteRef+branch), testutil.Reply{Stdout: sha}},
			{g("worktree", "add", tree, branch), testutil.Reply{}},
		}},
		{name: "RH-7_a_local_branch_that_differs_from_the_fed_ref_is_ErrBranchExists", tree: adopt, want: ErrBranchExists,
			script: []reapStep{
				{listCmd, emptyList},
				{g("show-ref", "--verify", "--quiet", headsRef+branch), testutil.Reply{}},
				{g("show-ref", "--verify", "--quiet", remoteRef+branch), testutil.Reply{}},
				{g("rev-parse", "--verify", headsRef+branch), testutil.Reply{Stdout: sha}},
				{g("rev-parse", "--verify", remoteRef+branch), testutil.Reply{Stdout: "bbb\n"}},
			}},
		{name: "RH-7_an_unreachable_host_is_ErrHostUnreachable_not_a_missing_worktree", tree: remoteWT,
			want: sshexec.ErrHostUnreachable, script: []reapStep{{listCmd, unreach}}},
		{name: "RH-7_an_unreachable_host_while_adding_is_ErrHostUnreachable", tree: remoteWT,
			want: sshexec.ErrHostUnreachable, script: []reapStep{
				{listCmd, emptyList},
				{g("show-ref", "--verify", "--quiet", headsRef+branch), exit1},
				{g("show-ref", "--verify", "--quiet", remoteRef+baseBranch), testutil.Reply{}},
				{g("worktree", "add", "-b", branch, tree, "origin/main"), unreach},
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runRemote(t, tc.script, func(m *Maker) error { return m.Prepare(t.Context(), remoteProject, tc.tree) }, tc.want)
		})
	}
}

func TestRemoteReleaseRH7(t *testing.T) {
	notAncestor := gIn(tree, "merge-base", "--is-ancestor", "HEAD", remoteRef+branch)
	clean := []reapStep{{statusCmd(tree), testutil.Reply{}}}
	tests := []struct {
		name   string
		script []reapStep
		want   error
	}{
		{name: "RH-7_release_removes_the_worktree_and_branch_without_a_fetch", script: append(append([]reapStep{}, clean...),
			reapStep{notAncestor, testutil.Reply{}},
			reapStep{g("worktree", "remove", tree), testutil.Reply{}},
			reapStep{g("branch", "-D", branch), testutil.Reply{}})},
		{name: "RH-7_release_of_unpushed_commits_is_ErrUnpushed", want: ErrUnpushed, script: append(append([]reapStep{}, clean...),
			reapStep{notAncestor, exit1})},
		{name: "RH-7_release_of_a_dirty_worktree_is_ErrDirty", want: ErrDirty,
			script: []reapStep{{statusCmd(tree), testutil.Reply{Stdout: " M a.go\n"}}}},
		{name: "RH-7_release_on_an_unreachable_host_is_ErrHostUnreachable", want: sshexec.ErrHostUnreachable,
			script: []reapStep{{statusCmd(tree), unreach}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runRemote(t, tc.script, func(m *Maker) error { return m.Release(t.Context(), remoteProject, tree, branch) }, tc.want)
		})
	}
}

func TestRemoteRemoveRH7(t *testing.T) {
	listed := testutil.Reply{Stdout: porcelain(tree, branch)}
	gone := []reapStep{
		{[]string{"rm", rmFlag, "--", tree}, testutil.Reply{}},
		{[]string{testProgram, "!", "-e", tree}, testutil.Reply{}},
	}
	removed := append([]reapStep{
		{listCmd, listed},
		{statusCmd(tree), testutil.Reply{}},
		{unpushedCmd(tree), testutil.Reply{}},
		{g("worktree", "remove", tree), testutil.Reply{}},
	}, gone...)
	tests := []struct {
		name   string
		script []reapStep
		want   error
	}{
		{name: "RH-7_remove_a_clean_pushed_worktree", script: removed},
		{name: "RH-7_remove_of_an_unlisted_directory_deletes_it_on_the_host", script: append([]reapStep{{listCmd, emptyList}}, gone...)},
		{name: "RH-7_remove_of_a_dirty_worktree_is_ErrDirty", want: ErrDirty, script: []reapStep{
			{listCmd, listed}, {statusCmd(tree), testutil.Reply{Stdout: "?? x\n"}}}},
		{name: "RH-7_remove_of_an_unpushed_worktree_is_ErrUnpushed", want: ErrUnpushed, script: []reapStep{
			{listCmd, listed}, {statusCmd(tree), testutil.Reply{}}, {unpushedCmd(tree), testutil.Reply{Stdout: "abc\n"}}}},
		{name: "RH-7_a_directory_that_stays_is_ErrLeftover", want: ErrLeftover, script: []reapStep{
			{listCmd, emptyList},
			{[]string{"rm", rmFlag, "--", tree}, testutil.Reply{}},
			{[]string{testProgram, "!", "-e", tree}, exit1}}},
		{name: "RH-7_remove_on_an_unreachable_host_is_ErrHostUnreachable", want: sshexec.ErrHostUnreachable,
			script: []reapStep{{listCmd, unreach}}},
		{name: "RH-7_remove_that_loses_the_host_while_deleting_is_ErrHostUnreachable", want: sshexec.ErrHostUnreachable,
			script: []reapStep{{listCmd, emptyList}, {[]string{"rm", rmFlag, "--", tree}, unreach}}},
		{name: "RH-7_remove_that_loses_the_host_while_checking_is_ErrHostUnreachable", want: sshexec.ErrHostUnreachable,
			script: []reapStep{{listCmd, emptyList}, {[]string{"rm", rmFlag, "--", tree}, testutil.Reply{}},
				{[]string{testProgram, "!", "-e", tree}, unreach}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runRemote(t, tc.script, func(m *Maker) error { return m.Remove(t.Context(), remoteProject, tree) }, tc.want)
		})
	}
}

func TestRemoteRemoveDetachedAndDeleteBranchRH7(t *testing.T) {
	gone := []reapStep{
		{[]string{"rm", rmFlag, "--", tree}, testutil.Reply{}},
		{[]string{testProgram, "!", "-e", tree}, testutil.Reply{}},
	}
	listed := testutil.Reply{Stdout: porcelain(tree, branch)}
	t.Run("RH-7_remove_detached_forces_the_removal_and_prunes", func(t *testing.T) {
		runRemote(t, append([]reapStep{{listCmd, listed}, {g("worktree", "remove", "--force", tree), testutil.Reply{}},
			{g("worktree", "prune"), testutil.Reply{}}}, gone...),
			func(m *Maker) error { return m.RemoveDetached(t.Context(), remoteProject, tree) }, nil)
	})
	t.Run("RH-7_remove_detached_on_an_unreachable_host_is_ErrHostUnreachable", func(t *testing.T) {
		runRemote(t, []reapStep{{listCmd, unreach}},
			func(m *Maker) error { return m.RemoveDetached(t.Context(), remoteProject, tree) }, sshexec.ErrHostUnreachable)
	})
	ref := g("show-ref", "--verify", "--quiet", headsRef+branch)
	t.Run("RH-7_delete_branch_removes_a_pushed_branch", func(t *testing.T) {
		runRemote(t, []reapStep{{ref, testutil.Reply{}},
			{g("rev-list", "--max-count=1", headsRef+branch, "--not", "--remotes"), testutil.Reply{}},
			{g("branch", "-D", branch), testutil.Reply{}}},
			func(m *Maker) error { return m.DeleteBranch(t.Context(), remoteProject, branch) }, nil)
	})
	t.Run("RH-7_delete_branch_of_a_missing_branch_is_nil", func(t *testing.T) {
		runRemote(t, []reapStep{{ref, exit1}},
			func(m *Maker) error { return m.DeleteBranch(t.Context(), remoteProject, branch) }, nil)
	})
	t.Run("RH-7_delete_branch_on_an_unreachable_host_is_not_reported_as_missing", func(t *testing.T) {
		runRemote(t, []reapStep{{ref, unreach}},
			func(m *Maker) error { return m.DeleteBranch(t.Context(), remoteProject, branch) }, sshexec.ErrHostUnreachable)
	})
}

func TestRemoteHostResolverFailsClosedRH7(t *testing.T) {
	p := remoteProject
	p.Host = "nowhere"
	local := testutil.NewRecordingRunner(t)
	m := NewHosted(local, func(string) (runtime.Runner, error) { return nil, errors.New("no such host") })
	if err := m.Remove(t.Context(), p, tree); !errors.Is(err, ErrGit) {
		t.Errorf("unknown host: err = %v, want ErrGit", err)
	}
	if err := New(local).Prepare(t.Context(), p, remoteWT); !errors.Is(err, ErrGit) {
		t.Errorf("no resolver: err = %v, want ErrGit", err)
	}
	local.Done()
}

func TestLockKeyIsHostAndPathRH7(t *testing.T) {
	m := New(testutil.NewRecordingRunner(t))
	a, b := remoteProject, remoteProject
	b.Host = "other"
	local := config.Project{Name: project, Path: repoPath}
	same := remoteProject
	if m.lock(a) != m.lock(same) {
		t.Error("one host and path must share a lock")
	}
	if m.lock(a) == m.lock(b) || m.lock(a) == m.lock(local) {
		t.Error("the same path on another host must not share a lock")
	}
}
