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
	lowRiskDocs  = "assets/**"
	gitDiff      = "diff"
	subjRefactor = "refactor: x"
)

var (
	firstSHA  = strings.Repeat("1", 16)
	filesArgv = []string{gitBin, "-C", repoDir, gitDiff, nameOnly, "-z", "origin/main..." + headSHA}
	msgsArgv  = append(slices.Clone(logArgv[:6]), "--no-merges",
		"--format=\x1e%H\x1f%s\x1f%b", "origin/main.."+headSHA)
)

// msgsOf answers the message log of the commits 1.. with their subjects and trailers.
func msgsOf(subjects ...[2]string) testutil.Reply {
	var b strings.Builder
	for i, s := range subjects {
		b.WriteString("\x1e" + strings.Repeat(string(rune('1'+i)), 16) + "\x1f" + s[0] + "\x1f" + s[1] + "\n")
	}
	return testutil.Reply{Stdout: b.String()}
}

// TestPushOrderGD13 covers SCENARIOS GD-13 to GD-15: the order of a head before any PR exists.
func TestPushOrderGD13(t *testing.T) {
	broken := &review.BrokenOrder{Commit: firstSHA[:12], Files: []string{srcFile}}
	tests := []struct {
		name  string
		log   testutil.Reply
		skip  []string
		files *testutil.Reply
		msgs  testutil.Reply
		// queries replaces the default history queries before the message log.
		queries func(*testutil.RecordingRunner)
		want    *review.BrokenOrder
		fails   bool
	}{
		{name: "GD-13_source_first_is_broken", log: logOf([]string{srcFile}, []string{testFile}), want: broken},
		{name: "GD-13_test_first_is_not_broken", log: logOf([]string{testFile}, []string{srcFile})},
		{name: "GD-14_no_commit_is_not_broken"},
		{name: "GD-16_a_dependency_bump_is_exempt", log: logOf([]string{srcFile}), msgs: msgsOf([2]string{"chore(deps): bump x", ""})},
		{name: "GD-16_a_ci_commit_without_go_is_exempt", log: logOf([]string{".github/workflows/ci.yml"}),
			msgs: msgsOf([2]string{"ci: cache", ""})},
		{name: "GD-16_a_ci_commit_with_go_is_broken", log: logOf([]string{srcFile}), msgs: msgsOf([2]string{"ci: x", ""}),
			want: broken},
		{name: "GD-16_a_test_first_trailer_exempts", log: logOf([]string{srcFile}),
			msgs: msgsOf([2]string{subjRefactor, "Test-First: none (pure refactor)"})},
		{name: "GD-16_a_waiver_line_in_the_body_exempts", log: logOf([]string{srcFile}),
			msgs: msgsOf([2]string{subjRefactor, "Why.\n\nTest-First: none (move)\n\nCo-Authored-By: a"})},
		{name: "GD-16_a_reason_with_a_closing_parenthesis_is_broken", log: logOf([]string{srcFile}),
			msgs: msgsOf([2]string{subjRefactor, "Test-First: none (move f())"}), want: broken},
		{name: "GD-16_a_trailer_without_reason_is_broken", log: logOf([]string{srcFile}),
			msgs: msgsOf([2]string{subjRefactor, "Test-First: none"}), want: broken},
		{name: "GD-16_source_after_an_exempt_bump_is_broken", log: logOf([]string{"go.mod"}, []string{"internal/y/y.go"}),
			msgs: msgsOf([2]string{"chore(deps): bump", ""}, [2]string{"feat: y", ""}),
			want: &review.BrokenOrder{Commit: strings.Repeat("2", 12), Files: []string{"internal/y/y.go"}},
			queries: func(rr *testutil.RecordingRunner) {
				rr.Expect(packagesArgv(strings.Repeat("2", 16), "internal/y/"), pkgX)
			}},
		{name: "GD-16_unreadable_messages_are_an_error", log: logOf([]string{srcFile}), msgs: gitFailure, fails: true,
			queries: func(rr *testutil.RecordingRunner) {
				rr.Expect(packagesArgv(firstSHA, "internal/x/"), pkgX)
				rr.Expect(showArgv(firstSHA, srcFile), testutil.Reply{})
			}},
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
			if tt.queries != nil {
				tt.queries(rr)
				rr.Expect(msgsArgv, tt.msgs)
			} else if tt.want != nil || tt.files != nil || tt.msgs.Stdout != "" {
				if strings.Contains(tt.log.Stdout, srcFile) {
					rr.Expect(packagesArgv(firstSHA, "internal/x/"), pkgX)
				}
				if f := strings.Split(strings.TrimSpace(tt.log.Stdout), "\n"); len(f) > 2 {
					rr.Expect(showArgv(firstSHA, f[2]), testutil.Reply{})
				}
			}
			if tt.queries == nil && (tt.msgs.Stdout != "" || tt.want != nil || tt.files != nil) {
				rr.Expect(msgsArgv, tt.msgs)
			}
			if tt.files != nil {
				rr.Expect(filesArgv, *tt.files)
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
