package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var (
	compareArgv = []string{"gh", api, "repos/" + repo + "/compare/" + headSHA + "..." + baseBranch}
	updateArgv  = []string{"gh", api, flagMethod, "PUT", "repos/" + repo + "/pulls/42/update-branch", "-f",
		"expected_head_sha=" + headSHA}
	pullArgv   = []string{"gh", api, "repos/" + repo + "/pulls/42"}
	mergesArgv = []string{"gh", api, flagMethod, methodPost, "repos/" + repo + "/merges", "-f", "base=feat/x", "-f",
		"head=" + baseBranch}
)

func TestBaseAhead(t *testing.T) {
	t.Run("MG-29_an_unreadable_answer_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(compareArgv, testutil.Reply{Stdout: "{"})
		if _, err := c.BaseAhead(context.Background(), repo, baseBranch, headSHA); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("MG-29_MG-30_counts_the_base_commits_and_lists_the_paths_they_add", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(compareArgv, testutil.Reply{Stdout: `{"ahead_by":2,"files":[` +
			`{"filename":"m/0061_a.sql","status":"added"},{"filename":"x.go","status":"modified"}]}`})
		got, err := c.BaseAhead(context.Background(), repo, baseBranch, headSHA)
		if diff := cmp.Diff(forge.BaseDiff{Commits: 2, Added: []string{"m/0061_a.sql"}}, got); err != nil || diff != "" {
			t.Errorf("BaseAhead err %v (-want +got):\n%s", err, diff)
		}
	})
}

var errAny = errors.New("any")

func TestUpdateBranch(t *testing.T) {
	pull := func(sha, from string) testutil.Reply {
		return testutil.Reply{Stdout: `{"head":{"sha":"` + sha + `","ref":"feat/x","repo":{"full_name":"` + from +
			`"}},"base":{"ref":"` + baseBranch + `"}}`}
	}
	merged := func(parent string) testutil.Reply {
		return testutil.Reply{Stdout: `{"sha":"m1","parents":[{"sha":"` + parent + `"},{"sha":"b1"}]}`}
	}
	failed := testutil.Reply{ExitCode: 1, Stderr: "HTTP 500"}
	for _, tc := range []struct {
		name  string
		pull  testutil.Reply
		argv  []string // the write after the PR read; nil for none
		write testutil.Reply
		merge string
		want  error // errAny is any error
	}{
		{name: "MG-43_names_the_merge_commit_on_top_of_the_head", pull: pull(headSHA, repo), argv: mergesArgv,
			write: merged(headSHA), merge: "m1"},
		{name: "MG-56_a_branch_that_holds_the_base_already_is_a_moved_head", pull: pull(headSHA, repo), argv: mergesArgv,
			want: forge.ErrHeadMoved},
		{name: "MG-43_a_fork_is_updated_bound_to_the_head_without_a_commit", pull: pull(headSHA, "other/fork"),
			argv: updateArgv, write: testutil.Reply{Stdout: `{"message":"Updating pull request branch."}`}},
		{name: "MG-43_a_moved_head_is_not_updated", pull: pull("other", repo), want: forge.ErrHeadMoved},
		{name: "MG-43_a_merge_onto_another_commit_is_a_moved_head", pull: pull(headSHA, repo), argv: mergesArgv,
			write: merged("other"), want: forge.ErrHeadMoved},
		{name: "MG-29_a_conflict_is_not_mergeable", pull: pull(headSHA, repo), argv: mergesArgv,
			write: testutil.Reply{ExitCode: 1, Stderr: "gh: Merge conflict (HTTP 409)"}, want: forge.ErrNotMergeable},
		{name: "MG-29_an_unreadable_pr", pull: testutil.Reply{Stdout: "{"}, want: forge.ErrUnreadable},
		{name: "MG-29_a_pr_without_a_head", pull: testutil.Reply{Stdout: "{}"}, want: forge.ErrUnreadable},
		{name: "MG-29_a_failed_pr_read", pull: failed, want: errAny},
		{name: "MG-29_an_unreadable_merge", pull: pull(headSHA, repo), argv: mergesArgv,
			write: testutil.Reply{Stdout: "{"}, want: forge.ErrUnreadable},
		{name: "MG-29_a_merge_without_parents", pull: pull(headSHA, repo), argv: mergesArgv,
			write: testutil.Reply{Stdout: `{"sha":"m1"}`}, want: forge.ErrUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(pullArgv, tc.pull)
			if tc.argv != nil {
				r.Expect(tc.argv, tc.write)
			}
			merge, err := c.UpdateBranch(context.Background(), repo, number, headSHA)
			if merge != tc.merge || (err != nil) != (tc.want != nil) || (!errors.Is(tc.want, errAny) && !errors.Is(err, tc.want)) {
				t.Errorf("UpdateBranch = %q, %v; want %q, %v", merge, err, tc.merge, tc.want)
			}
			r.Done()
		})
	}
	t.Run("MG-29_an_empty_head_is_refused_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		if _, err := c.UpdateBranch(context.Background(), repo, number, ""); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

var _ forge.BaseSync = (*github.Client)(nil)
