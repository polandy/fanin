package review_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	srcFile    = "internal/x/x.go"
	testFile   = "internal/x/x_test.go"
	specFile   = "docs/dev/spec/x.md"
	readmeFile = "README.md"
	wantOK     = "Test-first order: test first"
	wantBroken = "Test-first order: broken"
	isBroken   = "It is broken"
)

// logOf builds git log output: one record per commit, oldest first, each with its files.
func logOf(commits ...[]string) testutil.Reply {
	var b strings.Builder
	for i, files := range commits {
		b.WriteString("\x1e" + strings.Repeat(string(rune('1'+i)), 16) + "\n\n" + strings.Join(files, "\n") + "\n")
	}
	return testutil.Reply{Stdout: b.String()}
}

// orderPrompt runs a review whose git log answers log and returns the first claude prompt.
func orderPrompt(t *testing.T, log testutil.Reply) string {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(fetchArgv, testutil.Reply{})
	rr.Expect(parentsArgv, ownCommit)
	rr.Expect(addArgv, testutil.Reply{})
	rr.Expect(logArgv, log)
	rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
	rr.Expect(removeArgv, testutil.Reply{})
	f := newForge(nil, []forge.Comment{comment(9, readyBody)})
	if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
		t.Fatalf("Review: %v", err)
	}
	rr.Done()
	return promptOf(t, rr, 0)
}

// TestReviewTestFirstOrderOC60 covers SCENARIOS OC-60: fanind computes the test-first order from the first-parent chain.
func TestReviewTestFirstOrderOC60(t *testing.T) {
	tests := []struct {
		name    string
		log     testutil.Reply
		want    []string
		notWant []string
	}{
		{"test_then_source_is_test_first", logOf([]string{testFile}, []string{srcFile, specFile}),
			[]string{review.CommitOrderHeader, "oldest first", wantOK, testFile},
			[]string{isBroken}},
		{"source_then_test_is_broken", logOf([]string{srcFile}, []string{testFile}),
			[]string{wantBroken, "source first changes in " + strings.Repeat("1", 12), isBroken}, nil},
		{"one_commit_with_both_is_broken", logOf([]string{srcFile, testFile}),
			[]string{wantBroken, "no commit of its own"}, nil},
		{"source_without_any_test_is_broken", logOf([]string{srcFile}),
			[]string{wantBroken, "no commit changes test files"}, nil},
		{"docs_only_is_not_applicable", logOf([]string{specFile, readmeFile}),
			[]string{"Test-first order: not applicable"}, []string{isBroken}},
		{"a_merge_from_main_in_between_lists_no_files", logOf([]string{testFile}, nil, []string{srcFile}),
			[]string{wantOK, "2. " + strings.Repeat("2", 16) + ": \n"}, []string{isBroken}},
		{"docs_before_test_before_source_is_test_first", logOf([]string{specFile}, []string{"testdata/a.golden"},
			[]string{"cmd/x/main.go"}), []string{wantOK}, nil},
	}
	for _, tt := range tests {
		t.Run("OC-60_"+tt.name, func(t *testing.T) {
			p := orderPrompt(t, tt.log)
			for _, w := range tt.want {
				if !strings.Contains(p, w) {
					t.Errorf("prompt lacks %q:\n%s", w, p)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(p, w) {
					t.Errorf("prompt has %q:\n%s", w, p)
				}
			}
		})
	}
	t.Run("OC-60_the_prompt_forbids_overruling_the_verdict", func(t *testing.T) {
		p := orderPrompt(t, logOf([]string{"a_test.go"}, []string{"a.go"}))
		for _, w := range []string{"it is a fact", "Never judge the order from the listing"} {
			if !strings.Contains(p, w) {
				t.Errorf("prompt lacks %q", w)
			}
		}
	})
}

// TestReviewTestFirstOrderFailuresOC60 covers SCENARIOS OC-60: an unreadable history is an error, never a verdict.
func TestReviewTestFirstOrderFailuresOC60(t *testing.T) {
	tests := []struct {
		name string
		log  testutil.Reply
		want error
	}{
		{"git_log_fails", testutil.Reply{ExitCode: 128, Stderr: "fatal: bad revision"}, nil},
		{"empty_history", testutil.Reply{}, review.ErrUnreadable},
	}
	for _, tt := range tests {
		t.Run("OC-60_"+tt.name+"_posts_nothing", func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(fetchArgv, testutil.Reply{})
			rr.Expect(parentsArgv, ownCommit)
			rr.Expect(addArgv, testutil.Reply{})
			rr.Expect(logArgv, tt.log)
			rr.Expect(removeArgv, testutil.Reply{})
			f := newForge(nil, nil)
			_, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
			if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Fatalf("Review = %v, want an error %v", err, tt.want)
			}
			rr.Done()
			if len(f.posted()) != 0 {
				t.Errorf("statuses = %+v, want none", f.posted())
			}
		})
	}
}
