package review_test

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime/testutil"
)

// flagFirstParent is the git flag the order reads the diff of a commit with.
const flagFirstParent = "--first-parent"

func showArgv(sha, file string) []string {
	return []string{gitBin, "-C", repoDir, "show", flagFirstParent, "--format=", "--unified=0", "--no-color",
		"--no-ext-diff", "--no-textconv", sha, "--", ":(literal)" + file}
}

// diffQueries is the diff read of file at sha, none for no file.
func diffQueries(sha, file string) [][]string {
	if file == "" {
		return nil
	}
	return [][]string{showArgv(sha, file)}
}

// diffOf is git show output for one modified file with the given hunk lines.
func diffOf(lines ...string) testutil.Reply {
	return testutil.Reply{Stdout: "diff --git a/f b/f\nindex 1..2 100644\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n" +
		strings.Join(lines, "\n") + "\n"}
}

// TestCommentOnlyChangeOC71 covers SCENARIOS OC-71: a source file a commit changes in comments only is no source change.
func TestCommentOnlyChangeOC71(t *testing.T) {
	const sha, file = "1111111111111111", "web/a.ts"
	for _, tt := range []struct {
		name string
		diff testutil.Reply
		pass bool
	}{
		{"a_comment_line_is_no_source_change", diffOf("-// see a.md", "+// see b.md"), true},
		{"blank_lines_are_no_source_change", diffOf("-", "+  "), true},
		{"a_removed_line_like_a_header_is_judged_as_content", diffOf("--- x", "+// y"), false},
		{"a_code_line_is_source", diffOf("+// see b.md", "+const a = 1"), false},
		{"an_empty_diff_is_source", testutil.Reply{}, false},
		{"a_mode_change_is_source", testutil.Reply{Stdout: "diff --git a/f b/f\nold mode 100644\nnew mode 100755\n" +
			"index 1..2\n--- a/f\n+++ b/f\n@@ -1 +1 @@\n-// a\n+// b\n"}, false},
	} {
		t.Run("OC-71_"+tt.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(fetchArgv, testutil.Reply{})
			rr.Expect(logArgv, logOf([]string{file, specFile}))
			rr.Expect(showArgv(sha, file), tt.diff)
			if !tt.pass {
				rr.Expect(trailerArgv, testutil.Reply{})
			}
			_, facts, err := newSetup(rr, newForge(nil)).reviewer().Facts(context.Background(), request())
			if err != nil {
				t.Fatalf("Facts: %v", err)
			}
			rr.Done()
			if len(facts) != 1 || facts[0].Pass != tt.pass {
				t.Errorf("facts = %+v, want pass %t", facts, tt.pass)
			}
		})
	}
	t.Run("OC-71_an_extension_without_comment_rule_reads_no_diff", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(logArgv, logOf([]string{"web/a.css"}))
		rr.Expect(trailerArgv, testutil.Reply{})
		_, facts, err := newSetup(rr, newForge(nil)).reviewer().Facts(context.Background(), request())
		if err != nil {
			t.Fatalf("Facts: %v", err)
		}
		rr.Done()
		if len(facts) != 1 || facts[0].Pass {
			t.Errorf("facts = %+v, want a broken order", facts)
		}
	})
	t.Run("OC-71_an_unreadable_diff_is_an_error", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(logArgv, logOf([]string{file}))
		rr.Expect(showArgv(sha, file), gitFailure)
		_, facts, err := newSetup(rr, newForge(nil)).reviewer().Facts(context.Background(), request())
		if err == nil || facts != nil {
			t.Fatalf("Facts = %+v, %v, want an error and no fact", facts, err)
		}
		rr.Done()
	})
}
