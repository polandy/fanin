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

func TestUpdateBranch(t *testing.T) {
	t.Run("MG-29_merges_the_base_into_the_branch_bound_to_the_head", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(updateArgv, testutil.Reply{Stdout: `{"message":"Updating pull request branch."}`})
		if err := c.UpdateBranch(context.Background(), repo, number, headSHA); err != nil {
			t.Errorf("UpdateBranch = %v", err)
		}
	})
	t.Run("MG-29_an_empty_head_is_refused_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		if err := c.UpdateBranch(context.Background(), repo, number, ""); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

var _ forge.BaseSync = (*github.Client)(nil)
