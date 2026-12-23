package gitea_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/gitea"
)

var _ forge.MergeBases = (*gitea.Client)(nil)

func TestMergeBase(t *testing.T) {
	const key, sha = "merge_base", "b45e"
	tests := []struct {
		name  string
		reply http.HandlerFunc
		head  string
		want  string
		err   error
	}{
		{"QL-6_reads_the_merge_base_of_the_PR", reply(http.StatusOK, prWith(key, sha)), headSHA, sha, nil},
		{"QL-6_an_answer_without_one_is_unreadable", reply(http.StatusOK, prDoc()), headSHA, "", forge.ErrUnreadable},
		{"QL-6_a_moved_head_is_an_error", reply(http.StatusOK, prWith(key, sha)), "fff", "", forge.ErrHeadMoved},
		{"QL-6_a_missing_PR_is_not_found", raw(http.StatusNotFound, "no"), headSHA, "", forge.ErrNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.on(pullPath, tc.reply)
			got, err := f.client(t).MergeBase(context.Background(), repo, number, tc.head)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("MergeBase = %q, %v; want %q, %v", got, err, tc.want, tc.err)
			}
		})
	}
	t.Run("QL-6_an_invalid_PR_number_is_refused_before_the_call", func(t *testing.T) {
		if _, err := newFake(t).client(t).MergeBase(context.Background(), repo, 0, headSHA); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}
