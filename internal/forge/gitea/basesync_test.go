package gitea_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/gitea"
)

const (
	baseComparePath = "GET /api/v1/repos/acme/widget/compare/" + headSHA + "..." + baseBranch
	updatePath      = "POST /api/v1/repos/acme/widget/pulls/42/update"
	keyCommits      = "commits"
	keyTotal        = "total_commits"
)

func TestBaseAhead(t *testing.T) {
	t.Run("MG-29_a_server_error_is_an_error", func(t *testing.T) {
		f := newFake(t)
		f.on(baseComparePath, raw(http.StatusInternalServerError, "boom"))
		if _, err := f.client(t).BaseAhead(context.Background(), repo, baseBranch, headSHA); err == nil {
			t.Error("err = nil, want an error")
		}
	})
	t.Run("MG-29_MG-30_counts_the_base_commits_and_lists_the_paths_they_add", func(t *testing.T) {
		f := newFake(t)
		f.on(baseComparePath, reply(http.StatusOK, map[string]any{keyTotal: 2, keyCommits: []map[string]any{
			{keySHA: "c1", "files": []map[string]any{{keyFilename: "m/0061_a.sql", keyStatus: forge.StatusAdded}}},
			{keySHA: "c2", "files": []map[string]any{{keyFilename: "x.go", keyStatus: "modified"}}},
		}}))
		got, err := f.client(t).BaseAhead(context.Background(), repo, baseBranch, headSHA)
		if diff := cmp.Diff(forge.BaseDiff{Commits: 2, Added: []string{"m/0061_a.sql"}}, got); err != nil || diff != "" {
			t.Errorf("BaseAhead err %v (-want +got):\n%s", err, diff)
		}
	})
}

func TestUpdateBranch(t *testing.T) {
	t.Run("MG-29_a_refused_update_is_an_error", func(t *testing.T) {
		f := newFake(t)
		f.on(updatePath, raw(http.StatusConflict, "merge conflict"))
		if _, err := f.client(t).UpdateBranch(context.Background(), repo, number, headSHA); err == nil {
			t.Error("err = nil, want an error")
		}
	})
	t.Run("MG-29_merges_the_base_into_the_branch", func(t *testing.T) {
		f := newFake(t)
		f.on(updatePath, raw(http.StatusOK, ""))
		if merge, err := f.client(t).UpdateBranch(context.Background(), repo, number, headSHA); err != nil || merge != "" {
			t.Errorf("UpdateBranch = %q, %v; want no commit named", merge, err)
		}
		if got := f.callList(); len(got) != 1 || got[0] != updatePath {
			t.Errorf("calls = %q, want one update", got)
		}
	})
	t.Run("MG-29_an_empty_head_is_refused_before_the_call", func(t *testing.T) {
		f := newFake(t)
		if _, err := f.client(t).UpdateBranch(context.Background(), repo, number, ""); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

var _ forge.BaseSync = (*gitea.Client)(nil)
