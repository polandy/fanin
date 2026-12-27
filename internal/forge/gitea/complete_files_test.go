package gitea_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/gitea"
)

var _ forge.CompleteFiles = (*gitea.Client)(nil)

// see SCENARIOS QL-64
func TestCompleteFilesQL64(t *testing.T) {
	const files = `[{"filename":"a.go","status":"added"},{"filename":"b.go","status":"renamed","previous_filename":"Makefile"}]`
	read := func(t *testing.T, pull, list http.HandlerFunc) ([]forge.FileChange, error) {
		t.Helper()
		f := newFake(t)
		f.on(pullPath, pull)
		f.on(filesPath, list)
		return f.client(t).CompleteFiles(context.Background(), repo, number)
	}
	ok := func(body string) http.HandlerFunc { return raw(http.StatusOK, body) }
	t.Run("QL-64_lists_every_path_and_the_old_path_of_a_rename", func(t *testing.T) {
		got, err := read(t, ok(`{"number":42,"changed_files":2}`), ok(files))
		want := []forge.FileChange{{Path: "a.go", Status: forge.StatusAdded}, {Path: "b.go", From: "Makefile", Status: "renamed"}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("CompleteFiles err %v (-want +got):\n%s", err, diff)
		}
	})
	for name, tc := range map[string]struct {
		pull, list http.HandlerFunc
		want       error
	}{
		"a_cut_list":                    {ok(`{"changed_files":3}`), ok(files), forge.ErrUnreadable},
		"a_forge_without_a_count":       {ok(`{"number":42}`), ok(files), forge.ErrUnreadable},
		"a_count_that_cannot_be_read":   {raw(http.StatusBadGateway, "down"), ok(files), forge.ErrNetwork},
		"a_list_that_cannot_be_read":    {ok(`{"changed_files":2}`), raw(http.StatusBadGateway, "down"), forge.ErrNetwork},
		"an_empty_path":                 {ok(`{"changed_files":1}`), ok(`[{"filename":""}]`), forge.ErrUnreadable},
		"a_rename_without_its_old_path": {ok(`{"changed_files":1}`), ok(`[{"filename":"b","status":"renamed"}]`), forge.ErrUnreadable},
	} {
		t.Run("QL-64_"+name+"_is_an_error", func(t *testing.T) {
			if got, err := read(t, tc.pull, tc.list); !errors.Is(err, tc.want) || got != nil {
				t.Errorf("CompleteFiles = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
	t.Run("QL-64_a_repo_without_an_owner_is_refused", func(t *testing.T) {
		if _, err := newFake(t).client(t).CompleteFiles(context.Background(), "widget", number); err == nil {
			t.Error("CompleteFiles of a bad repo = nil error")
		}
	})
}

// see SCENARIOS QL-64
func TestPatchesTooLargeQL64(t *testing.T) {
	f := newFake(t)
	f.on("GET /api/v1/repos/acme/widget/pulls/42.diff", raw(http.StatusOK, strings.Repeat("x", gitea.MaxBody+1)))
	_, err := f.client(t).Patches(context.Background(), repo, number)
	if !errors.Is(err, forge.ErrTooLarge) || !errors.Is(err, forge.ErrUnreadable) {
		t.Errorf("err = %v, want ErrTooLarge that is unreadable too", err)
	}
}
