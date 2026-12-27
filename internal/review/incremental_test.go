package review_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const incrementalMark = "Incremental review"

var (
	sinceAncestorArgv = []string{gitBin, "-C", repoDir, "merge-base", "--is-ancestor", parentSHA, headSHA}
	sinceDiffArgv     = []string{gitBin, "-C", repoDir, "diff", "--name-only", parentSHA, headSHA}
)

// notReadyParent is a forge whose last review, on parentSHA, was posted with state and the comment notReadyBody.
func notReadyParent(state forge.StatusState) *fakeForge {
	f := newForge([]forge.Comment{comment(9, notReadyBody)},
		[]forge.Comment{comment(9, notReadyBody), comment(10, readyBody)})
	f.statuses = []forge.Status{{Repo: repo, SHA: parentSHA, Context: gate.ReviewContext, State: state}}
	return f
}

func sinceRequest() review.Request {
	req := request()
	req.Since = parentSHA
	return req
}

// claudePrompt is the prompt of the first claude run rr saw.
func claudePrompt(t *testing.T, rr *testutil.RecordingRunner) string {
	t.Helper()
	for _, c := range rr.Calls() {
		if c.Argv[0] == claudeBin {
			return string(c.Stdin)
		}
	}
	t.Fatalf("no claude run in %v", rr.Calls())
	return ""
}

// see SCENARIOS OC-16
func TestReviewIncremental(t *testing.T) {
	t.Run("OC-16_a_fix_push_in_the_files_of_a_not_ready_review_reviews_only_its_diff", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(sinceAncestorArgv, testutil.Reply{})
		rr.Expect(sinceDiffArgv, testutil.Reply{Stdout: sinceFiles})
		scriptRun(rr)
		f := notReadyParent(forge.StatusFailure)
		s := newSetup(rr, f)
		s.texts = keptTexts(t, parentSHA, notReadyBody)
		got, err := s.reviewer().Review(context.Background(), sinceRequest())
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		if got.Since != parentSHA || got.Verdict != review.Ready || got.Kind != model.ReviewFixDiff {
			t.Errorf("Result = %+v, want a ready incremental review since %s", got, parentSHA)
		}
		p := claudePrompt(t, rr)
		for _, want := range []string{incrementalMark, "git diff " + parentSHA + ".." + headSHA,
			"internal/x.go:3 lacks a test"} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt lacks %q:\n%s", want, p)
			}
		}
	})

	full := []struct {
		name   string
		state  forge.StatusState
		req    review.Request
		script func(rr *testutil.RecordingRunner)
	}{
		{"OC-16_a_fix_that_touches_a_file_the_review_did_not_name_gets_a_full_review", forge.StatusFailure,
			sinceRequest(), func(rr *testutil.RecordingRunner) {
				rr.Expect(sinceAncestorArgv, testutil.Reply{})
				rr.Expect(sinceDiffArgv, testutil.Reply{Stdout: "internal/x.go\ninternal/y.go\n"})
			}},
		{"OC-16_a_path_only_part_of_a_named_one_is_not_named", forge.StatusFailure, sinceRequest(),
			func(rr *testutil.RecordingRunner) {
				rr.Expect(sinceAncestorArgv, testutil.Reply{})
				rr.Expect(sinceDiffArgv, testutil.Reply{Stdout: "x.go\n"})
			}},
		{"OC-16_a_head_that_does_not_build_on_the_reviewed_one_gets_a_full_review", forge.StatusFailure,
			sinceRequest(), func(rr *testutil.RecordingRunner) {
				rr.Expect(sinceAncestorArgv, testutil.Reply{ExitCode: 1})
			}},
		{"OC-16_after_a_ready_review_the_fix_diff_rule_does_not_apply", forge.StatusSuccess, sinceRequest(),
			func(*testutil.RecordingRunner) {}},
		{"OC-16_without_a_reviewed_head_the_review_is_full", forge.StatusFailure, request(),
			func(*testutil.RecordingRunner) {}},
	}
	for _, tc := range full {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(fetchArgv, testutil.Reply{})
			rr.Expect(parentsArgv, ownCommit)
			tc.script(rr)
			scriptRun(rr)
			s := newSetup(rr, notReadyParent(tc.state))
			s.texts = keptTexts(t, parentSHA, notReadyBody)
			got, err := s.reviewer().Review(context.Background(), tc.req)
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			rr.Done()
			if got.Since != "" {
				t.Errorf("Since = %q, want a full review", got.Since)
			}
			if p := claudePrompt(t, rr); strings.Contains(p, incrementalMark) {
				t.Errorf("prompt is incremental:\n%s", p)
			}
		})
	}

	t.Run("OC-16_an_unreadable_ancestry_answer_is_an_error_and_posts_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(sinceAncestorArgv, testutil.Reply{ExitCode: 128, Stderr: "fatal: bad object"})
		f := notReadyParent(forge.StatusFailure)
		s := newSetup(rr, f)
		s.texts = keptTexts(t, parentSHA, notReadyBody)
		_, err := s.reviewer().Review(context.Background(), sinceRequest())
		var exit *runtime.ExitError
		if !errors.As(err, &exit) {
			t.Errorf("err = %v, want the git exit error", err)
		}
		rr.Done()
		if n := len(f.posted()); n != 1 {
			t.Errorf("posted %+v, want only the earlier review", f.posted())
		}
	})
}

// see SCENARIOS OC-17
func TestReviewSkipPaths(t *testing.T) {
	skip := []string{"docs/**", "*.md", "config/*.yaml"}

	t.Run("OC-17_a_PR_that_touches_only_listed_paths_is_ready_without_a_run", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		f := newForge()
		f.prFiles = []string{"docs/user/a.md", "README.md", "internal/notes.md", "config/fleet.yaml"}
		s := newSetup(rr, f)
		s.cfg.SkipPaths = skip
		got, err := s.reviewer().Review(context.Background(), request())
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		want := review.Result{HeadSHA: headSHA, Verdict: review.Ready, Text: review.SkipText, Kind: model.ReviewSkipped,
			Decisions: review.DecisionsKey(""), Base: baseBranch}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Result (-want +got):\n%s", diff)
		}
		wantSt := []forge.Status{{Repo: repo, SHA: headSHA, Context: gate.ReviewContext, State: forge.StatusSuccess,
			Description: review.SkipText}}
		if diff := cmp.Diff(wantSt, f.posted()); diff != "" {
			t.Errorf("posted (-want +got):\n%s", diff)
		}
		if r := headGate(t, f); !r.Verdict.IsGreen() {
			t.Errorf("gate = %s, want GREEN", r)
		}
		if ev := s.events.all(); len(ev) != 0 {
			t.Errorf("a skipped review recorded %+v, want no usage", ev)
		}
	})

	for name, files := range map[string][]string{
		"OC-17_a_PR_with_one_unlisted_path_is_reviewed": {"docs/a.md", "config/sub/fleet.yaml"},
		"OC-17_a_PR_without_files_is_reviewed":          {},
	} {
		t.Run(name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			scriptOK(rr, testutil.Reply{Stdout: okJSON})
			f := newForge(nil, []forge.Comment{comment(9, readyBody)})
			f.prFiles = files
			s := newSetup(rr, f)
			s.cfg.SkipPaths = skip
			if _, err := s.reviewer().Review(context.Background(), request()); err != nil {
				t.Fatalf("Review: %v", err)
			}
			rr.Done()
		})
	}

	t.Run("OC-17_without_skip_paths_the_files_are_not_read", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		f.prFiles = []string{"docs/a.md"}
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		if f.fileCalls != 0 {
			t.Errorf("read the files %d times, want none", f.fileCalls)
		}
	})

	t.Run("OC-17_unreadable_files_are_an_error_and_run_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		f := newForge()
		f.filesErr = forge.ErrUnreadable
		s := newSetup(rr, f)
		s.cfg.SkipPaths = skip
		if _, err := s.reviewer().Review(context.Background(), request()); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want %v", err, forge.ErrUnreadable)
		}
		rr.Done()
		if len(f.posted()) != 0 {
			t.Errorf("posted %+v, want nothing", f.posted())
		}
	})

	t.Run("OC-17_a_bad_pattern_is_an_invalid_spec_before_anything_runs", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		f := newForge()
		s := newSetup(rr, f)
		s.cfg.SkipPaths = []string{"docs/["}
		if _, err := s.reviewer().Review(context.Background(), request()); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("err = %v, want %v", err, runtime.ErrInvalidSpec)
		}
		rr.Done()
		if f.fileCalls != 0 {
			t.Errorf("read the files %d times, want none", f.fileCalls)
		}
	})
}
