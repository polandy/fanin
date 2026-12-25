package review_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	lowRiskDocs = "assets/**"
	gitDiff     = "diff"
)

var (
	firstSHA  = strings.Repeat("1", 16)
	filesArgv = []string{gitBin, "-C", repoDir, gitDiff, nameOnly, "-z", "origin/main..." + headSHA}
)

// TestPushOrderGD13 covers SCENARIOS GD-13 to GD-15: the order of a head before any PR exists.
func TestPushOrderGD13(t *testing.T) {
	broken := &review.BrokenOrder{Commit: firstSHA[:12], Files: []string{srcFile}}
	tests := []struct {
		name  string
		log   testutil.Reply
		skip  []string
		files *testutil.Reply
		want  *review.BrokenOrder
		fails bool
	}{
		{name: "GD-13_source_first_is_broken", log: logOf([]string{srcFile}, []string{testFile}), want: broken},
		{name: "GD-13_test_first_is_not_broken", log: logOf([]string{testFile}, []string{srcFile})},
		{name: "GD-14_no_commit_is_not_broken"},
		{name: "GD-14_low_risk_files_only_are_not_broken", log: logOf([]string{srcFile}), skip: []string{lowRiskDocs},
			files: &testutil.Reply{Stdout: "assets/a.svg\x00assets/b.svg\x00"}},
		{name: "GD-14_another_file_is_broken", log: logOf([]string{srcFile}), skip: []string{lowRiskDocs},
			files: &testutil.Reply{Stdout: "assets/a.svg\x00" + srcFile + "\x00"}, want: broken},
		{name: "GD-15_unreadable_files_are_an_error", log: logOf([]string{srcFile}), skip: []string{lowRiskDocs},
			files: &gitFailure, fails: true},
		{name: "GD-15_unreadable_history_is_an_error", log: gitFailure, fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(logArgv, tt.log)
			if tt.want != nil || tt.files != nil {
				rr.Expect(packagesArgv(firstSHA, "internal/x/"), pkgX)
				rr.Expect(showArgv(firstSHA, srcFile), testutil.Reply{})
			}
			if tt.files != nil {
				rr.Expect(filesArgv, *tt.files)
			}
			if tt.want != nil {
				rr.Expect(trailerArgv, testutil.Reply{})
			}
			got, err := review.PushOrder(context.Background(), rr, review.Request{Project: project, Dir: repoDir,
				Head: headSHA}, baseBranch, tt.skip)
			if (err != nil) != tt.fails {
				t.Fatalf("PushOrder error = %v, want an error: %t", err, tt.fails)
			}
			rr.Done()
			if d := cmp.Diff(tt.want, got); d != "" {
				t.Errorf("order (-want +got):\n%s", d)
			}
		})
	}
	t.Run("GD-15_an_invalid_skip_pattern_is_an_error", func(t *testing.T) {
		_, err := review.PushOrder(context.Background(), testutil.NewRecordingRunner(t), review.Request{Project: project,
			Dir: repoDir, Head: headSHA}, baseBranch, []string{"[a"})
		if !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("PushOrder = %v, want ErrInvalidSpec", err)
		}
	})
	t.Run("GD-13_the_file_list_is_cut", func(t *testing.T) {
		b := review.BrokenOrder{Files: slices.Repeat([]string{srcFile}, 32)}
		if got := b.FileList(); strings.Count(got, srcFile) != 30 || !strings.HasSuffix(got, "(+2 more files)") {
			t.Errorf("FileList = %q, want 30 files and the count of the rest", got)
		}
	})
}
