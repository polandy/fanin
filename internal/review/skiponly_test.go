package review_test

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const docsGlob = "docs/**"

// TestSkipPathsOnlyVF63 covers SCENARIOS VF-63: only a change that review_skip_paths cover whole is "a change of
// skip paths only", never an order the push guard exempts commit by commit.
func TestSkipPathsOnlyVF63(t *testing.T) {
	changed := git("diff", "--name-only", "-z", "origin/main..."+headSHA)
	for _, tt := range []struct {
		name  string
		reply testutil.Reply
		skip  []string
		want  bool
		fails bool
	}{
		{name: "every_file_is_covered", reply: testutil.Reply{Stdout: docOne + "\x00docs/b/c.md\x00"}, skip: []string{docsGlob}, want: true},
		{name: "one_file_is_not_covered", reply: testutil.Reply{Stdout: docOne + "\x00internal/x/x.go\x00"}, skip: []string{docsGlob}},
		{name: "no_skip_paths", reply: testutil.Reply{Stdout: docOne + "\x00"}},
		{name: "an_unreadable_diff_is_an_error", reply: gitFailure, skip: []string{docsGlob}, fails: true},
	} {
		t.Run("VF-63_"+tt.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			if len(tt.skip) > 0 {
				rr.Expect(changed, tt.reply)
			}
			got, err := review.SkipPathsOnly(context.Background(), rr, review.Request{Project: project, Dir: repoDir,
				Head: headSHA}, baseBranch, tt.skip)
			rr.Done()
			if (err != nil) != tt.fails || got != tt.want {
				t.Errorf("SkipPathsOnly = %v, %v, want %v, error %v", got, err, tt.want, tt.fails)
			}
		})
	}
	t.Run("VF-63_a_pattern_no_path_matches_is_an_error", func(t *testing.T) {
		got, err := review.SkipPathsOnly(context.Background(), testutil.NewRecordingRunner(t), review.Request{
			Project: project, Dir: repoDir, Head: headSHA}, baseBranch, []string{"[a"})
		if err == nil || got {
			t.Errorf("SkipPathsOnly = %v, %v, want an error", got, err)
		}
	})
}
