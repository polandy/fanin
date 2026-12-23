package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/runtime/testutil"
)

func TestMergeBaseRead(t *testing.T) {
	p := testConfig().Projects[0]
	argv := []string{gitBin, "-C", treeA1, "merge-base", headRev, "origin/" + p.Base}
	t.Run("BR-18_the_merge_base_is_read_from_the_base_branch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(argv, testutil.Reply{Stdout: ownRedBase + "\n"})
		got, err := GitBranchWork{Runner: r}.MergeBase(t.Context(), p, treeA1)
		r.Done()
		if err != nil || got != ownRedBase {
			t.Errorf("MergeBase = %q, %v; want %q", got, err, ownRedBase)
		}
	})
	t.Run("BR-18_a_failed_git_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: "fatal: not a commit"})
		got, err := GitBranchWork{Runner: r}.MergeBase(t.Context(), p, treeA1)
		r.Done()
		if err == nil || got != "" {
			t.Errorf("MergeBase = %q, %v; want an error", got, err)
		}
	})
}
