package review_test

import (
	"context"
	"errors"
	"slices"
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

// orderPrompt runs a review whose git log answers log and returns the first claude prompt; each of queries answers
// pkgX, which as a diff changes no line, and trailerArgv answers no commit message.
func orderPrompt(t *testing.T, log testutil.Reply, queries ...[]string) string {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(fetchArgv, testutil.Reply{})
	rr.Expect(parentsArgv, ownCommit)
	rr.Expect(addArgv, testutil.Reply{})
	rr.Expect(logArgv, log)
	for _, argv := range queries {
		reply := pkgX
		if slices.Equal(argv, trailerArgv) {
			reply = testutil.Reply{}
		}
		rr.Expect(argv, reply)
	}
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
		greps   [][]string
	}{
		{"test_then_source_is_test_first", logOf([]string{testFile}, []string{srcFile, specFile}),
			[]string{review.CommitOrderHeader, "oldest first", wantOK, testFile},
			[]string{isBroken}, nil},
		{"source_then_test_is_broken", logOf([]string{srcFile}, []string{testFile}),
			[]string{wantBroken, "source first changes in " + strings.Repeat("1", 12), isBroken}, nil,
			[][]string{packagesArgv(strings.Repeat("1", 16), "internal/x/"),
				showArgv(strings.Repeat("1", 16), srcFile), trailerArgv}},
		{"one_commit_with_both_is_broken", logOf([]string{srcFile, testFile}),
			[]string{wantBroken, "no commit of its own"}, nil,
			[][]string{packagesArgv(strings.Repeat("1", 16), "internal/x/"),
				showArgv(strings.Repeat("1", 16), srcFile), trailerArgv}},
		{"source_without_any_test_is_broken", logOf([]string{srcFile}),
			[]string{wantBroken, "no commit changes test files"}, nil,
			[][]string{packagesArgv(strings.Repeat("1", 16), "internal/x/"),
				showArgv(strings.Repeat("1", 16), srcFile), trailerArgv}},
		{"docs_only_is_not_applicable", logOf([]string{specFile, readmeFile}),
			[]string{"Test-first order: not applicable"}, []string{isBroken}, nil},
		{"a_merge_from_main_in_between_lists_no_files", logOf([]string{testFile}, nil, []string{srcFile}),
			[]string{wantOK, "2. " + strings.Repeat("2", 16) + ": \n"}, []string{isBroken}, nil},
		{"docs_before_test_before_source_is_test_first", logOf([]string{specFile}, []string{"testdata/a.golden"},
			[]string{"cmd/x/main.go"}), []string{wantOK}, nil, nil},
	}
	for _, tt := range tests {
		t.Run("OC-60_"+tt.name, func(t *testing.T) {
			p := orderPrompt(t, tt.log, tt.greps...)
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

// TestReviewTestFirstRepoTestFilesOC61 covers SCENARIOS OC-61: shell test scripts and fixtures are test files, and a
// rewritten history is judged on its own commits only.
func TestReviewTestFirstRepoTestFilesOC61(t *testing.T) {
	const (
		script  = "scripts/release-fixture-pr.sh"
		cases   = "tests/fixtures/release-fixture-pr/cases.txt"
		oldSHA  = "1111111111111111"
		testSHA = "2222222222222222"
	)
	tests := []struct {
		name    string
		log     testutil.Reply
		want    []string
		notWant []string
		diffOf  string
	}{
		{"shell_test_script_and_fixture_first_is_test_first",
			logOf([]string{"scripts/test-release-fixture-pr.sh", cases}, []string{script, ".github/workflows/ci.yml"},
				[]string{"docs/dev/releasing.md"}), []string{wantOK, "tests first change in " + oldSHA[:12]}, []string{isBroken}, ""},
		{"underscore_and_suffix_test_scripts_count", logOf([]string{"bin/test_cli.sh", "tools/lint-test.sh"},
			[]string{"bin/cli.sh"}), []string{wantOK}, []string{isBroken}, ""},
		{"bats_and_fixture_dirs_count", logOf([]string{"spec/cli.bats", "fixtures/a.json"}, []string{"bin/cli.sh"}),
			[]string{wantOK}, []string{isBroken}, ""},
		{"a_branch_with_no_test_commit_stays_broken", logOf([]string{script}, []string{"docs/dev/releasing.md"}),
			[]string{wantBroken, "no commit changes test files"}, nil, script},
		{"a_script_named_like_a_tester_is_still_source", logOf([]string{"scripts/attest.sh"}),
			[]string{wantBroken}, nil, "scripts/attest.sh"},
	}
	for _, tt := range tests {
		t.Run("OC-61_"+tt.name, func(t *testing.T) {
			queries := diffQueries(oldSHA, tt.diffOf)
			if queries != nil {
				queries = append(queries, trailerArgv)
			}
			p := orderPrompt(t, tt.log, queries...)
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
	t.Run("OC-61_a_rewrite_that_puts_the_test_first_turns_the_verdict_ok", func(t *testing.T) {
		before := orderPrompt(t, logOf([]string{script, "scripts/mirror.sh"}),
			showArgv(oldSHA, script), trailerArgv)
		if !strings.Contains(before, wantBroken) || !strings.Contains(before, oldSHA[:12]) {
			t.Fatalf("before the rewrite want broken naming %s:\n%s", oldSHA[:12], before)
		}
		after := orderPrompt(t, logOf([]string{"docs/dev/x.md"}, []string{"scripts/test-release-fixture-pr.sh", cases},
			[]string{script}))
		if !strings.Contains(after, wantOK) || !strings.Contains(after, "tests first change in "+testSHA[:12]) {
			t.Errorf("after the rewrite want test first naming %s:\n%s", testSHA[:12], after)
		}
		if strings.Contains(after, isBroken) {
			t.Errorf("after the rewrite the prompt still calls the order broken:\n%s", after)
		}
	})
}
