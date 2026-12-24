package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
)

const (
	freshTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	otherTree = "1111111111111111111111111111111111111111"
)

// The git subcommands whose answers the tests script.
const (
	askMergeTree = "merge-tree"
	askMergeBase = "merge-base"
)

// gitReply is the answer of one git subcommand; code is its exit code.
type gitReply struct {
	out  string
	code int
}

func scriptedGit(replies map[string]gitReply) gitRun {
	return func(_ context.Context, args ...string) (string, error) {
		r := replies[args[0]]
		if r.code != 0 {
			return r.out, &runtime.ExitError{Code: r.code}
		}
		return r.out, nil
	}
}

// see SCENARIOS MG-43
func TestPureMerge(t *testing.T) {
	errAny := errors.New("any")
	for _, tc := range []struct {
		name    string
		replies map[string]gitReply
		want    error // nil is pure; errAny is a failed git command, neither a verdict nor an answer
		text    string
	}{
		{"a_clean_merge_with_the_fresh_tree", map[string]gitReply{askMergeTree: {out: freshTree + "\n"},
			rhRevParse: {out: freshTree + "\n"}}, nil, ""},
		{"a_hand_edit", map[string]gitReply{askMergeTree: {out: freshTree + "\n"}, rhRevParse: {out: otherTree + "\n"}},
			errNotPure, "changes a fresh merge does not"},
		{"a_conflict", map[string]gitReply{askMergeTree: {out: freshTree + "\nCONFLICT", code: 1}},
			errNotPure, "conflict"},
		{"a_second_parent_off_the_base", map[string]gitReply{askMergeBase: {code: 1}}, errNotPure,
			"not on origin/main"},
		{"an_unreadable_ancestry", map[string]gitReply{askMergeBase: {code: 128}}, errAny, ""},
		{"a_failed_merge-tree", map[string]gitReply{askMergeTree: {code: 129}}, errAny, ""},
		{"a_merge-tree_without_a_tree", nil, errGitAnswer, "git version"},
		{"an_unreadable_tree", map[string]gitReply{askMergeTree: {out: freshTree}, rhRevParse: {code: 128}}, errAny, ""},
	} {
		t.Run("MG-43_"+tc.name, func(t *testing.T) {
			err := pureMerge(t.Context(), scriptedGit(tc.replies), "new", "old", "base", "origin/main")
			switch {
			case errors.Is(tc.want, errAny):
				if err == nil || errors.Is(err, errNotPure) || errors.Is(err, errGitAnswer) {
					t.Errorf("Pure = %v, want the git error", err)
				}
			case !errors.Is(err, tc.want) || (tc.text != "" && !strings.Contains(err.Error(), tc.text)):
				t.Errorf("Pure = %v, want %v naming %q", err, tc.want, tc.text)
			}
		})
	}
}

// see SCENARIOS MG-43
func TestCommitParents(t *testing.T) {
	t.Run("MG-43_the_parents_of_another_commit_are_an_unreadable_answer", func(t *testing.T) {
		_, err := commitParents(t.Context(), scriptedGit(map[string]gitReply{"rev-list": {out: "other old base\n"}}), "new")
		if !errors.Is(err, errGitAnswer) {
			t.Errorf("Parents = %v, want %v", err, errGitAnswer)
		}
	})
}
