package worktree

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	project    = "alpha"
	repoPath   = "/srv/alpha"
	baseBranch = "main"
	tree       = "/srv/alpha-7-retry-the-gate"
	branch     = "fix/7-retry-the-gate"
)

func TestFor(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	tests := []struct {
		name     string
		project  config.Project
		task     string
		analysis bool
		text     string
		want     Tree
	}{
		{name: "SP-12_type_and_slug_from_a_conventional_hint", project: p, task: "alpha-7",
			text: "fix(gate): retry the gate", want: Tree{Path: tree, Branch: branch}},
		{name: "SP-12_a_hint_without_a_known_type_is_a_feat", project: p, task: "alpha-8",
			text: "Add a Dark Mode!", want: Tree{Path: "/srv/alpha-8-add-a-dark-mode", Branch: "feat/8-add-a-dark-mode"}},
		{name: "SP-12_an_unknown_prefix_stays_in_the_slug", project: p, task: "alpha-9", text: "wip: thing",
			want: Tree{Path: "/srv/alpha-9-wip-thing", Branch: "feat/9-wip-thing"}},
		{name: "SP-12_an_analysis_is_a_docs_branch", project: p, task: "alpha-3", analysis: true,
			text: "Why is CI slow?", want: Tree{Path: "/srv/alpha-3-analysis-why-is-ci", Branch: "docs/3-analysis-why-is-ci"}},
		{name: "SP-12_no_text_leaves_the_task_number", project: p, task: "alpha-4",
			want: Tree{Path: "/srv/alpha-4", Branch: "feat/4"}},
		{name: "SP-12_a_foreign_task_id_is_kept_whole", project: p, task: "chain-x-2", text: "docs: readme",
			want: Tree{Path: "/srv/alpha-chain-x-2-readme", Branch: "docs/chain-x-2-readme"}},
		{name: "SP-12_the_configured_worktree_dir", task: "alpha-5", text: "test: cover it",
			project: config.Project{Name: project, Path: repoPath, WorktreeDir: "/work/trees"},
			want:    Tree{Path: "/work/trees/alpha-5-cover-it", Branch: "test/5-cover-it"}},
		{name: "SP-12_a_long_text_is_cut_at_a_word", project: p, task: "alpha-6",
			text: "refactor: internationalization localization accessibility observability",
			want: Tree{Path: "/srv/alpha-6-internationalization-localization",
				Branch: "refactor/6-internationalization-localization"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := For(tc.project, tc.task, tc.analysis, tc.text)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("For (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("SP-12_two_tasks_of_one_project_never_share_a_worktree", func(t *testing.T) {
		a, b := For(p, "alpha-1", false, "fix: same text"), For(p, "alpha-2", false, "fix: same text")
		if a.Path == b.Path || a.Branch == b.Branch {
			t.Errorf("For = %+v and %+v, want distinct paths and branches", a, b)
		}
	})
}

// noRemote is git's stderr for an unreachable origin.
const noRemote = "could not read from remote"

func git(args ...string) []string { return append([]string{gitProgram, "-C", repoPath}, args...) }

const (
	sameSHA  = "abc\n"
	otherSHA = "def\n"
)

const headRev = "HEAD"

func listing(entries ...[2]string) string {
	out := "worktree " + repoPath + "\nHEAD aaa\nbranch refs/heads/main\n\n"
	for _, e := range entries {
		out += "worktree " + e[0] + "\nHEAD bbb\nbranch refs/heads/" + e[1] + "\n\n"
	}
	return out
}

func TestPrepare(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	list := git("worktree", "list", "--porcelain")
	fetch := git("fetch", "--quiet", "origin", baseBranch)
	show := git("show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	add := git("worktree", "add", "-b", branch, tree, "origin/main")
	ok := testutil.Reply{}
	missing := testutil.Reply{ExitCode: 1}
	type step struct {
		argv  []string
		reply testutil.Reply
	}
	tests := []struct {
		name    string
		script  []step
		wantErr error
	}{
		{name: "SP-12_adds_the_worktree_on_a_new_branch_from_the_fresh_base",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, missing}, {fetch, ok}, {add, ok}}},
		{name: "SP-12_a_follow_up_run_reuses_its_worktree",
			script: []step{{list, testutil.Reply{Stdout: listing([2]string{tree, branch})}}}},
		{name: "SP-12_a_path_on_another_branch_is_refused",
			script:  []step{{list, testutil.Reply{Stdout: listing([2]string{tree, "fix/other"})}}},
			wantErr: ErrInUse},
		{name: "SP-12_a_branch_checked_out_elsewhere_is_refused",
			script:  []step{{list, testutil.Reply{Stdout: listing([2]string{"/srv/alpha-old", branch})}}},
			wantErr: ErrInUse},
		{name: "SP-12_an_existing_branch_is_refused",
			script:  []step{{list, testutil.Reply{Stdout: listing()}}, {show, ok}},
			wantErr: ErrBranchExists},
		{name: "SP-12_a_failed_add_fails_the_prepare",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, missing}, {fetch, ok},
				{add, testutil.Reply{ExitCode: 128, Stderr: "fatal: '" + tree + "' already exists"}}},
			wantErr: ErrGit},
		{name: "SP-12_a_full_disk_fails_the_prepare",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, missing}, {fetch, ok},
				{add, testutil.Reply{ExitCode: 128, Stderr: "fatal: No space left on device"}}},
			wantErr: ErrGit},
		{name: "SP-12_a_failed_fetch_adds_nothing",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, missing},
				{fetch, testutil.Reply{ExitCode: 128, Stderr: noRemote}}},
			wantErr: ErrGit},
		{name: "SP-12_an_unreadable_worktree_list_adds_nothing",
			script:  []step{{list, testutil.Reply{ExitCode: 128, Stderr: "not a git repository"}}},
			wantErr: ErrGit},
		{name: "SP-12_an_unreadable_branch_check_adds_nothing",
			script:  []step{{list, testutil.Reply{Stdout: listing()}}, {show, testutil.Reply{Err: errors.New("no git")}}},
			wantErr: ErrGit},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			for _, s := range tc.script {
				r.Expect(s.argv, s.reply)
			}
			err := New(r).Prepare(t.Context(), p, Tree{Path: tree, Branch: branch})
			if tc.wantErr == nil && err != nil {
				t.Errorf("Prepare = %v, want nil", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("Prepare = %v, want %v", err, tc.wantErr)
			}
			r.Done()
		})
	}
}

func TestPrepareAdopt(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	list := git("worktree", "list", "--porcelain")
	show := git("show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	remote := git("ls-remote", "--exit-code", "origin", "refs/heads/"+branch)
	fetch := git("fetch", "--quiet", "origin", branch)
	add := git("worktree", "add", "-b", branch, tree, "origin/"+branch)
	local := git("rev-parse", "--verify", "refs/heads/"+branch)
	origin := git("rev-parse", "--verify", "refs/remotes/origin/"+branch)
	checkout := git("worktree", "add", tree, branch)
	ok := testutil.Reply{}
	type step struct {
		argv  []string
		reply testutil.Reply
	}
	tests := []struct {
		name    string
		script  []step
		wantErr error
	}{
		{name: "SP-17_adopts_the_pushed_branch_in_a_fresh_worktree",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, testutil.Reply{ExitCode: 1}},
				{remote, ok}, {fetch, ok}, {add, ok}}},
		{name: "SP-17_a_worktree_that_has_the_branch_is_reused",
			script: []step{{list, testutil.Reply{Stdout: listing([2]string{tree, branch})}}}},
		{name: "SP-17_a_branch_checked_out_elsewhere_is_refused",
			script:  []step{{list, testutil.Reply{Stdout: listing([2]string{"/srv/alpha-old", branch})}}},
			wantErr: ErrInUse},
		{name: "SP-17_a_branch_missing_on_origin_is_refused",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, testutil.Reply{ExitCode: 1}},
				{remote, testutil.Reply{ExitCode: 2}}},
			wantErr: ErrBranchMissing},
		{name: "SP-17_an_unreadable_origin_adds_nothing",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, testutil.Reply{ExitCode: 1}},
				{remote, testutil.Reply{ExitCode: 128, Stderr: noRemote}}},
			wantErr: ErrGit},
		{name: "SP-17_a_local_branch_equal_to_origin_is_checked_out_at_the_path",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, ok}, {remote, ok}, {fetch, ok},
				{local, testutil.Reply{Stdout: sameSHA}}, {origin, testutil.Reply{Stdout: sameSHA}}, {checkout, ok}}},
		{name: "SP-17_a_local_branch_that_diverges_from_origin_is_refused",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, ok}, {remote, ok}, {fetch, ok},
				{local, testutil.Reply{Stdout: sameSHA}}, {origin, testutil.Reply{Stdout: otherSHA}}},
			wantErr: ErrBranchExists},
		{name: "SP-17_a_local_branch_with_the_branch_gone_from_origin_is_refused",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, ok},
				{remote, testutil.Reply{ExitCode: 2}}},
			wantErr: ErrBranchMissing},
		{name: "SP-17_an_unreadable_local_branch_adds_nothing",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, ok}, {remote, ok}, {fetch, ok},
				{local, testutil.Reply{ExitCode: 128, Stderr: "fatal: bad ref"}}},
			wantErr: ErrGit},
		{name: "SP-17_a_refused_checkout_of_the_local_branch_fails",
			script: []step{{list, testutil.Reply{Stdout: listing()}}, {show, ok}, {remote, ok}, {fetch, ok},
				{local, testutil.Reply{Stdout: sameSHA}}, {origin, testutil.Reply{Stdout: sameSHA}},
				{checkout, testutil.Reply{ExitCode: 128}}},
			wantErr: ErrGit},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			for _, s := range tc.script {
				r.Expect(s.argv, s.reply)
			}
			err := New(r).Prepare(t.Context(), p, Tree{Path: tree, Branch: branch, Adopt: true})
			if tc.wantErr == nil && err != nil {
				t.Errorf("Prepare = %v, want nil", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("Prepare = %v, want %v", err, tc.wantErr)
			}
			r.Done()
		})
	}
}

func TestPrepareHeld(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	const old = "/srv/alpha-old"
	r := testutil.NewRecordingRunner(t)
	r.Expect(git("worktree", "list", "--porcelain"), testutil.Reply{Stdout: listing([2]string{old, branch})})
	err := New(r).Prepare(t.Context(), p, Tree{Path: tree, Branch: branch, Adopt: true})
	var held *HeldError
	if !errors.As(err, &held) || !errors.Is(err, ErrInUse) {
		t.Fatalf("Prepare = %v, want a *HeldError matching ErrInUse", err)
	}
	if held.Holder != old || held.Branch != branch {
		t.Errorf("HeldError = %+v, want holder %s of branch %s", held, old, branch)
	}
	r.Done()
}

func TestRelease(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	const old = "/srv/alpha-old"
	status := statusCmd(old)
	fetch := git("fetch", "--quiet", "origin", branch)
	pushed := []string{gitProgram, "-C", old, "merge-base", "--is-ancestor", headRev, "refs/remotes/origin/" + branch}
	remove := git("worktree", "remove", old)
	del := git("branch", "-D", branch)
	ok := testutil.Reply{}
	type step struct {
		argv  []string
		reply testutil.Reply
	}
	tests := []struct {
		name    string
		script  []step
		wantErr error
	}{
		{name: "SP-19_a_clean_pushed_worktree_is_removed_with_its_local_branch",
			script: []step{{status, ok}, {fetch, ok}, {pushed, ok}, {remove, ok}, {del, ok}}},
		{name: "SP-19_a_dirty_worktree_stays",
			script:  []step{{status, testutil.Reply{Stdout: " M main.go\n"}}},
			wantErr: ErrDirty},
		{name: "SP-19_an_unpushed_head_stays",
			script:  []step{{status, ok}, {fetch, ok}, {pushed, testutil.Reply{ExitCode: 1}}},
			wantErr: ErrUnpushed},
		{name: "SP-19_an_unreadable_status_stays",
			script:  []step{{status, testutil.Reply{ExitCode: 128, Stderr: "fatal: not a git repository"}}},
			wantErr: ErrGit},
		{name: "SP-19_an_unreadable_origin_stays",
			script:  []step{{status, ok}, {fetch, testutil.Reply{ExitCode: 128, Stderr: noRemote}}},
			wantErr: ErrGit},
		{name: "SP-19_a_failed_push_check_stays",
			script:  []step{{status, ok}, {fetch, ok}, {pushed, testutil.Reply{ExitCode: 128, Stderr: "bad object"}}},
			wantErr: ErrGit},
		{name: "SP-19_a_refused_remove_keeps_the_branch",
			script:  []step{{status, ok}, {fetch, ok}, {pushed, ok}, {remove, testutil.Reply{ExitCode: 128}}},
			wantErr: ErrGit},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			for _, s := range tc.script {
				r.Expect(s.argv, s.reply)
			}
			err := New(r).Release(t.Context(), p, old, branch)
			if tc.wantErr == nil && err != nil {
				t.Errorf("Release = %v, want nil", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("Release = %v, want %v", err, tc.wantErr)
			}
			r.Done()
		})
	}
}

func TestOwns(t *testing.T) {
	p := config.Project{Name: "widget", Path: "/work/widget"}
	prefix := Prefix(p, "widget-9")
	for dir, want := range map[string]bool{
		"/work/widget-9":          true,
		"/work/widget-9-continue": true,
		"/work/widget-99-other":   false,
		"/work/widget-3-old":      false,
	} {
		if got := Owns(prefix, dir); got != want {
			t.Errorf("Owns(%q, %q) = %t, want %t", prefix, dir, got, want)
		}
	}
}

// see SCENARIOS CH-81
func TestPrepareStacked(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	remoteP := p
	remoteP.Host = "build1"
	const head, onto = "abc123", "feat/6-pred"
	stacked := Tree{Path: tree, Branch: branch, From: head, FromBranch: onto}
	adopting := stacked
	adopting.Adopt = true
	list := git("worktree", "list", "--porcelain")
	show := git("show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	remoteRef := git("ls-remote", "--exit-code", "origin", "refs/heads/"+branch)
	ok := testutil.Reply{}
	type step struct {
		argv  []string
		reply testutil.Reply
	}
	missing := []step{{list, testutil.Reply{Stdout: listing()}}, {show, testutil.Reply{ExitCode: 1}}}
	for name, c := range map[string]struct {
		p      config.Project
		tree   Tree
		script []step
		want   error
		msg    string
	}{
		"CH-81_a_stacked_branch_starts_at_the_predecessors_head": {p: p, tree: stacked,
			script: append(slices.Clone(missing), step{git("fetch", "--quiet", "origin", onto), ok},
				step{git("worktree", "add", "-b", branch, tree, head), ok})},
		"CH-81_an_unfetchable_predecessor_adds_nothing": {p: p, tree: stacked,
			script: append(slices.Clone(missing),
				step{git("fetch", "--quiet", "origin", onto), testutil.Reply{ExitCode: 128, Stderr: noRemote}}),
			want: ErrGit},
		"CH-81_a_remote_project_is_refused": {p: remoteP, tree: stacked, want: ErrGit,
			msg: "project " + project + ": a branch from " + onto + " needs a local project; the mirror feeds only the base"},
		"CH-81_adopt_wins": {p: p, tree: adopting,
			script: append(slices.Clone(missing), step{remoteRef, ok}, step{git("fetch", "--quiet", "origin", branch), ok},
				step{git("worktree", "add", "-b", branch, tree, "origin/"+branch), ok})},
	} {
		t.Run(name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			for _, st := range c.script {
				r.Expect(st.argv, st.reply)
			}
			err := New(r).Prepare(t.Context(), c.p, c.tree)
			if !errors.Is(err, c.want) {
				t.Errorf("Prepare = %v, want %v", err, c.want)
			}
			if c.msg != "" && (err == nil || !strings.Contains(err.Error(), c.msg)) {
				t.Errorf("Prepare = %v, want %q", err, c.msg)
			}
			r.Done()
		})
	}
}
