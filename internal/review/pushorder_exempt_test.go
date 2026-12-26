package review_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	pureMoveLine = "Test-First: none (pure move)"
	secondSHA    = "2222222222222222"
	thirdSHA     = "3333333333333333"
	workflowFile = ".github/workflows/ci.yml"
	quietSubject = "feat: y"
	docOne       = "docs/a.md"
)

// messagesOf is the trailer log of commits 1.. with the given messages.
func messagesOf(messages ...string) testutil.Reply {
	var b strings.Builder
	for i, m := range messages {
		b.WriteString(strings.Repeat(string(rune('1'+i)), 16) + "\n" + m + "\n\x00")
	}
	return testutil.Reply{Stdout: b.String()}
}

// commitDiff is the read of the diff of sha against its parent.
func commitDiff(sha string, reply testutil.Reply) read {
	return read{git(append(diffFlags(), sha+"^", sha)...), reply}
}

// moveReads are the reads that prove the move of func A from x.go to y.go in commit sha.
func moveReads(sha string) []read {
	return []read{commitDiff(sha, testutil.Reply{Stdout: moveDiff(movedA, yAfter)}),
		blob(sha+"^", srcFile, lines(xBefore)),
		blob(sha, srcFile, xAfterRead.reply.Stdout), blob(sha, yFile, lines(yAfter))}
}

// packagesReads are the helper checks of the commits, each of which changes Go files of internal/x.
func packagesReads(shas ...string) []read {
	var rs []read
	for _, sha := range shas {
		rs = append(rs, read{packagesArgv(sha, "internal/x/"), pkgX})
	}
	return rs
}

// pushOrder runs PushOrder on commits whose trailer log answers messages, between the reads before and after it.
func pushOrder(t *testing.T, commits [][]string, before []read, messages testutil.Reply,
	after ...read) (*review.BrokenOrder, error) {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(logArgv, logOf(commits...))
	for _, q := range before {
		rr.Expect(q.argv, q.reply)
	}
	rr.Expect(trailerArgv, messages)
	for _, q := range after {
		rr.Expect(q.argv, q.reply)
	}
	got, err := review.PushOrder(context.Background(), rr, review.Request{Project: project, Dir: repoDir, Head: headSHA},
		baseBranch, nil)
	rr.Done()
	return got, err
}

// TestPushOrderPureMoveGD16 covers SCENARIOS GD-16: the push order leaves out a commit proved to be a pure move.
func TestPushOrderPureMoveGD16(t *testing.T) {
	move, source := []string{srcFile, yFile}, []string{wFile}
	for _, tt := range []struct {
		name     string
		commits  [][]string
		shas     []string
		messages []string
	}{
		{"a_plain_same-package_move_passes", [][]string{move}, []string{firstSHA}, []string{"refactor: a\n\n" + pureMoveLine}},
		{"a_move_before_a_test_and_its_source_passes", [][]string{move, {testFile}, source}, []string{firstSHA, thirdSHA},
			[]string{"refactor: a\n\n" + pureMoveLine, "test: y", quietSubject}},
	} {
		t.Run("GD-16_"+tt.name, func(t *testing.T) {
			before := append(packagesReads(tt.shas...), read{showArgv(firstSHA, srcFile), diffOf("-func A() {}")})
			got, err := pushOrder(t, tt.commits, before, messagesOf(tt.messages...), moveReads(firstSHA)...)
			if err != nil || got != nil {
				t.Errorf("PushOrder = %+v, %v, want no broken order", got, err)
			}
		})
	}
}

// TestPushOrderRefusedGD16 covers SCENARIOS GD-16: every commit that is no proved pure move keeps the order broken.
func TestPushOrderRefusedGD16(t *testing.T) {
	goFile := []read{{packagesArgv(firstSHA, "internal/x/"), pkgX}, {showArgv(firstSHA, srcFile), diffOf("+var a = 1")}}
	twoMoves := append(packagesReads(firstSHA, secondSHA), read{showArgv(firstSHA, srcFile), diffOf("-func A() {}")})
	notAccepted := func(reason string) string {
		return `reason "` + reason + `" is not accepted; use pure move, or commit the failing test first`
	}
	says := func(sha, failed string) string {
		return "the trailer of " + sha[:12] + " says pure move, but " + failed
	}
	changed := testutil.Reply{Stdout: edited(srcFile, "@@ -3 +3 @@\n-func A() int { return 1 }\n+func A() int { return 2 }\n")}
	broken := func(sha, note string, files ...string) *review.BrokenOrder {
		return &review.BrokenOrder{Commit: sha[:12], Files: files, Note: note}
	}
	for _, tt := range []struct {
		name          string
		commits       [][]string
		before, after []read
		messages      []string
		want          *review.BrokenOrder
	}{
		{name: "a_free_reason", commits: [][]string{{srcFile}}, before: goFile,
			messages: []string{"refactor: a\n\nTest-First: none (pure refactor)"},
			want:     broken(firstSHA, notAccepted("pure refactor"), srcFile)},
		{name: "a_config_only_reason", commits: [][]string{{srcFile}}, before: goFile,
			messages: []string{"chore: a\n\nTest-First: none (config only)"},
			want:     broken(firstSHA, notAccepted("config only"), srcFile)},
		{name: "a_pure_move_trailer_on_a_code_change", commits: [][]string{{srcFile}}, before: goFile,
			messages: []string{"refactor: a\n\n" + pureMoveLine},
			after: []read{commitDiff(firstSHA, changed),
				blob(firstSHA+"^", srcFile, "package x\n\nfunc A() int { return 1 }\n"),
				blob(firstSHA, srcFile, "package x\n\nfunc A() int { return 2 }\n")},
			want: broken(firstSHA, says(firstSHA, xRemoves+
				`"func A() int { return 1 }", which is not added byte for byte in a file of the same build`), srcFile)},
		{name: "an_unproved_commit_after_a_proved_one", commits: [][]string{{srcFile, yFile}, {wFile}}, before: twoMoves,
			messages: []string{"refactor: a\n\n" + pureMoveLine, quietSubject}, after: moveReads(firstSHA),
			want: broken(secondSHA, "", wFile)},
		{name: "a_proved_commit_after_an_unproved_one", commits: [][]string{{srcFile}, {srcFile, yFile}}, before: twoMoves,
			messages: []string{quietSubject, "refactor: a\n\n" + pureMoveLine}, want: broken(firstSHA, "", srcFile)},
		{name: "a_dependency_bump_with_a_code_change", commits: [][]string{{srcFile}}, before: goFile,
			messages: []string{"chore(deps): bump x"}, want: broken(firstSHA, "", srcFile)},
		{name: "a_ci_commit_with_a_code_change", commits: [][]string{{srcFile}}, before: goFile,
			messages: []string{"ci: x"}, want: broken(firstSHA, "", srcFile)},
		{name: "a_ci_commit_with_a_workflow_only", commits: [][]string{{workflowFile}},
			before:   []read{{showArgv(firstSHA, workflowFile), diffOf("+run: a")}},
			messages: []string{"ci: cache"}, want: broken(firstSHA, "", workflowFile)},
		{name: "an_empty_diff", commits: [][]string{{srcFile}}, before: goFile,
			messages: []string{"refactor: a\n\n" + pureMoveLine}, after: []read{commitDiff(firstSHA, testutil.Reply{})},
			want: broken(firstSHA, says(firstSHA, "its diff does not hold "+srcFile), srcFile)},
		{name: "a_file_that_does_not_parse", commits: [][]string{{srcFile}}, before: goFile,
			messages: []string{"refactor: a\n\n" + pureMoveLine},
			after:    []read{commitDiff(firstSHA, changed), blob(firstSHA+"^", srcFile, "package x\n\nfunc {\n")},
			want:     broken(firstSHA, says(firstSHA, srcFile+" does not parse"), srcFile)},
	} {
		t.Run("GD-16_"+tt.name+"_is_refused", func(t *testing.T) {
			got, err := pushOrder(t, tt.commits, tt.before, messagesOf(tt.messages...), tt.after...)
			if err != nil {
				t.Fatalf("PushOrder: %v", err)
			}
			if d := cmp.Diff(tt.want, got); d != "" {
				t.Errorf("order (-want +got):\n%s", d)
			}
		})
	}
	pureMove := messagesOf("refactor: a\n\n" + pureMoveLine)
	for _, tt := range []struct {
		name     string
		messages testutil.Reply
		after    []read
	}{
		{"the_messages", gitFailure, nil},
		{"the_diff", pureMove, []read{commitDiff(firstSHA, gitFailure)}},
		{"a_file", pureMove, []read{commitDiff(firstSHA, changed), {blobArgv(firstSHA+"^", srcFile), gitFailure}}},
	} {
		t.Run("GD-16_a_failing_git_read_of_"+tt.name+"_is_an_error", func(t *testing.T) {
			got, err := pushOrder(t, [][]string{{srcFile}}, goFile, tt.messages, tt.after...)
			if err == nil || got != nil {
				t.Errorf("PushOrder = %+v, %v, want an error and no order", got, err)
			}
		})
	}
}

// TestPushOrderContextLineGD16 covers SCENARIOS GD-16: a diff line that is no change, as git prints with
// diff.interHunkContext or diff.suppressBlankEmpty, is no proof of a pure move.
func TestPushOrderContextLineGD16(t *testing.T) {
	goFile := []read{{packagesArgv(firstSHA, "internal/x/"), pkgX}, {showArgv(firstSHA, srcFile), diffOf("+var a = 1")}}
	for _, tt := range []struct{ name, hunk string }{
		{"a_context_line", "@@ -1,2 +1,2 @@\n package x\n-func A() {}\n+func A() int { return 2 }\n"},
		{"an_empty_context_line", "@@ -1,3 +1,3 @@\n\n-func A() {}\n+func A() int { return 2 }\n"},
		{"a_line_of_no_known_kind", "@@ -1 +1 @@\n?func A() {}\n"},
	} {
		t.Run("GD-16_"+tt.name+"_is_refused", func(t *testing.T) {
			diff := testutil.Reply{Stdout: edited(srcFile, tt.hunk)}
			got, err := pushOrder(t, [][]string{{srcFile}}, goFile, messagesOf("refactor: a\n\n"+pureMoveLine),
				commitDiff(firstSHA, diff))
			if err != nil {
				t.Fatalf("PushOrder: %v", err)
			}
			if got == nil || !strings.Contains(got.Note, "its diff holds a line that is no change") {
				t.Errorf("PushOrder = %+v, want a broken order whose note names the line that is no change", got)
			}
		})
	}
}

// TestPushOrderTrailerOfOwnMessageGD16 covers SCENARIOS GD-16: a commit's trailer is a line of its own message, so
// text in another message, even a record separator and a commit id, plants none.
func TestPushOrderTrailerOfOwnMessageGD16(t *testing.T) {
	first := strings.Repeat("1", 16)
	planted := "docs: b\n\n\x1e" + first + "\n" + pureMoveLine
	goFile := []read{{packagesArgv(firstSHA, "internal/x/"), pkgX}, {showArgv(firstSHA, srcFile), diffOf("-func A() {}")}}
	got, err := pushOrder(t, [][]string{{srcFile, yFile}, {docOne}}, goFile, messagesOf("refactor: a", planted))
	if err != nil {
		t.Fatalf("PushOrder: %v", err)
	}
	if got == nil || got.Commit != firstSHA[:12] {
		t.Errorf("PushOrder = %+v, want the first commit broken, its message has no trailer", got)
	}
}

// TestPushOrderSymlinkGD16 covers SCENARIOS GD-16: a Go file turned into a symlink, or a symlink into a file, is no
// pure move, whatever the lines of its diff say.
func TestPushOrderSymlinkGD16(t *testing.T) {
	goFile := []read{{packagesArgv(firstSHA, "internal/x/"), pkgX}, {showArgv(firstSHA, srcFile), diffOf("-func A() {}")}}
	for _, tt := range []struct{ name, header string }{
		{"a_new_symlink", "new file mode 120000\n"},
		{"a_deleted_symlink", "deleted file mode 120000\n"},
		{"a_new_gitlink", "new file mode 160000\n"},
	} {
		t.Run("GD-16_"+tt.name+"_is_refused", func(t *testing.T) {
			diff := moveDiff(movedA, yAfter) + "diff --git a/" + zFile + " b/" + zFile + "\n" + tt.header +
				"--- /dev/null\n+++ b/" + zFile + "\n@@ -0,0 +1 @@\n+y.go\n"
			got, err := pushOrder(t, [][]string{{srcFile, yFile, zFile}}, goFile,
				messagesOf("refactor: a\n\n"+pureMoveLine), commitDiff(firstSHA, testutil.Reply{Stdout: diff}))
			if err != nil {
				t.Fatalf("PushOrder: %v", err)
			}
			if got == nil || !strings.Contains(got.Note, "changes its mode or is binary") {
				t.Errorf("PushOrder = %+v, want a broken order whose note names the mode", got)
			}
		})
	}
}
