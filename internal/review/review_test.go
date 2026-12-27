package review_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/scope"
)

// scriptOK queues a whole review of a head with own changes: fetch, parents, worktree, the claude replies and the removal.
func scriptOK(rr *testutil.RecordingRunner, claude ...testutil.Reply) {
	rr.Expect(fetchArgv, testutil.Reply{})
	rr.Expect(parentsArgv, ownCommit)
	rr.Expect(addArgv, testutil.Reply{})
	rr.Expect(logArgv, testFirstLog)
	for _, r := range claude {
		rr.Expect(claudeArgv, r)
	}
	rr.Expect(removeArgv, testutil.Reply{})
}

func TestReview(t *testing.T) {
	t.Run("OC-3_detached_worktree_read_only_tools_and_status_on_the_head", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge([]forge.Comment{comment(1, "lgtm")}, []forge.Comment{comment(1, "lgtm"), comment(9, readyBody)})
		s := newSetup(rr, f)
		got, err := s.reviewer().Review(context.Background(), request())
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		calls := rr.Calls()
		claude := calls[4]
		if claude.Dir != worktree {
			t.Errorf("claude runs in %q, want the worktree %q", claude.Dir, worktree)
		}
		for _, c := range []runtime.Cmd{calls[2], claude} {
			if diff := cmp.Diff([]string{review.LFSSkipEnv}, c.Env); diff != "" {
				t.Errorf("%q env (-want +got):\n%s", c.Argv, diff)
			}
		}
		prompt := string(claude.Stdin)
		for _, want := range []string{"/pr-review 42", headSHA, "review only", "skip the fix step", "do not run make ci",
			"skip the CI status and branch freshness sections"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt lacks %q:\n%s", want, prompt)
			}
		}
		for _, tool := range review.AllowedTools {
			if strings.Contains(tool, "push") || strings.Contains(tool, "merge") || tool == "Edit" || tool == "Write" {
				t.Errorf("allowed tool %q writes", tool)
			}
		}
		if !strings.Contains(strings.Join(review.AllowedTools, ","), "Bash(gh pr comment:*)") {
			t.Errorf("allowed tools %v lack the comment", review.AllowedTools)
		}
		want := []forge.Status{{Repo: repo, SHA: headSHA, Context: gate.ReviewContext, State: forge.StatusSuccess,
			Description: review.DescriptionReady, TargetURL: commentURL}}
		if diff := cmp.Diff(want, f.posted()); diff != "" {
			t.Errorf("statuses (-want +got):\n%s", diff)
		}
		if got.HeadSHA != headSHA || got.Verdict != review.Ready || got.CommentURL != commentURL {
			t.Errorf("result = %+v", got)
		}
		if got.Text != "## PR quality review Head "+headSHA+". - No findings. Merge readiness: Ready" {
			t.Errorf("text = %q", got.Text)
		}
	})
	t.Run("OC-3_not_ready_posts_a_failure_status", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge([]forge.Comment{}, []forge.Comment{comment(9, notReadyBody)})
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		st := f.posted()
		if len(st) != 1 || st[0].State != forge.StatusFailure || st[0].Description != review.DescriptionNotReady {
			t.Errorf("statuses = %+v, want one failure", st)
		}
		if r := headGate(t, f); r.Verdict != gate.Red {
			t.Errorf("gate = %s, want RED", r)
		}
	})
	t.Run("OC-3_text_is_cut_to_1500_chars", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		long := "## PR quality review\n" + strings.Repeat("- ä finding\n", 400) + "```fanin-findings\n[]\n```\n```fanin-blockers\n[" + openBlocker + "]\n```\nMerge readiness: Not ready"
		f := newForge(nil, []forge.Comment{comment(9, long)})
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if n := len([]rune(got.Text)); n != review.TextLimit || review.TextLimit != 1500 {
			t.Errorf("text has %d chars, limit %d; want 1500", n, review.TextLimit)
		}
		if strings.Contains(got.Text, "\n") {
			t.Errorf("text spans lines: %q", got.Text[:80])
		}
	})
	t.Run("OC-3_timeout_is_1800s_and_the_worktree_is_removed", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect(removeArgv, testutil.Reply{})
		h := hangingClaude{RecordingRunner: rr, started: make(chan struct{})}
		f := newForge(nil)
		s := newSetup(h, f)
		errc := make(chan error, 1)
		go func() {
			_, err := s.reviewer().Review(context.Background(), request())
			errc <- err
		}()
		<-h.started
		s.clock.Advance(reviewTimeout - time.Second)
		select {
		case err := <-errc:
			t.Fatalf("Review returned before the timeout: %v", err)
		default:
		}
		s.clock.Advance(time.Second)
		if err := <-errc; !errors.Is(err, headless.ErrTimeout) {
			t.Errorf("err = %v; want ErrTimeout after %s", err, reviewTimeout)
		}
		rr.Done()
		if len(f.posted()) != 0 {
			t.Errorf("a timed out review posted %+v", f.posted())
		}
	})
	t.Run("OC-3_configured_skill_model_and_timeout", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect([]string{claudeBin, "-p", "--output-format", "json", flagModel, "opus", "--allowedTools",
			strings.Join(review.AllowedTools, ",")}, testutil.Reply{Stdout: okJSON})
		rr.Expect(removeArgv, testutil.Reply{})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		s := newSetup(rr, f)
		s.cfg = review.Config{Skill: "/team-review", Model: "opus", Timeout: time.Minute}
		if _, err := s.reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		if p := string(rr.Calls()[4].Stdin); !strings.HasPrefix(p, "/team-review 42\n") {
			t.Errorf("prompt = %q, want the configured skill first", p)
		}
	})
}

func TestReviewFailures(t *testing.T) {
	sudo := testutil.Reply{ExitCode: 1, Stderr: "sudo: a terminal is required to read the password; " +
		"either use the -S option to read from standard input or configure an askpass helper\n" +
		"sudo: a password is required"}
	tests := []struct {
		name string
		// claude is the scripted claude replies; nil means the run never starts.
		claude   []testutil.Reply
		comments [][]forge.Comment
		want     error
	}{
		{"OC-14_no_new_comment_twice_is_an_error", []testutil.Reply{{Stdout: okJSON}, {Stdout: okJSON}},
			[][]forge.Comment{{comment(1, readyBody)}}, review.ErrNoComment},
		{"OC-14_no_comment_at_all_twice_is_an_error", []testutil.Reply{{Stdout: okJSON}, {Stdout: okJSON}}, nil,
			review.ErrNoComment},
		{"OC-3_failed_run_is_an_error", []testutil.Reply{{ExitCode: 1, Stderr: "boom"}}, nil, nil},
		{"OC-5_no_text_is_an_error", []testutil.Reply{{Stdout: `{"is_error":false,"result":""}`}}, nil,
			runtime.ErrOddAnswer},
		{"OC-5_sudo_password_prompt_is_an_error", []testutil.Reply{sudo}, nil, review.ErrSudoPassword},
		{"OC-5_no_header_twice_is_an_error", []testutil.Reply{{Stdout: okJSON}, {Stdout: okJSON}},
			[][]forge.Comment{{}, {comment(9, "Looks fine.\nMerge readiness: Ready")},
				{comment(9, "Still fine.\nMerge readiness: Ready")}}, review.ErrUnreadable},
		{"QL-13_no_findings_block_twice_is_an_error", []testutil.Reply{{Stdout: okJSON}, {Stdout: okJSON}},
			[][]forge.Comment{{}, {comment(9, noBlockBody)}}, review.ErrUnreadable},
		{"QL-13_malformed_findings_block_twice_is_an_error", []testutil.Reply{{Stdout: okJSON}, {Stdout: okJSON}},
			[][]forge.Comment{{}, {comment(9, "## PR quality review\n"+block("[{")+"\nMerge readiness: Ready")}},
			review.ErrUnreadable},
		{"OC-5_no_verdict_twice_is_an_error", []testutil.Reply{{Stdout: okJSON}, {Stdout: okJSON}},
			[][]forge.Comment{{}, {comment(9, "## PR quality review\n- fine")}}, review.ErrUnreadable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			scriptOK(rr, tc.claude...)
			f := newForge(tc.comments...)
			s := newSetup(rr, f)
			_, err := s.reviewer().Review(context.Background(), request())
			if err == nil {
				t.Fatal("Review succeeded, want an error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			rr.Done()
			if len(f.posted()) != 0 {
				t.Errorf("a failed review posted %+v", f.posted())
			}
			if r := headGate(t, f); r.Verdict != gate.Red || !strings.Contains(r.String(), "no review for head") {
				t.Errorf("gate = %s, want RED without a review", r)
			}
		})
	}
	t.Run("OC-5_sudo_error_names_the_fix", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, sudo)
		_, err := newSetup(rr, newForge()).reviewer().Review(context.Background(), request())
		if err == nil || !strings.Contains(err.Error(), "NOPASSWD") {
			t.Errorf("err = %v, want the sudoers hint", err)
		}
	})
}

func TestReviewUnreadableForge(t *testing.T) {
	for _, cfg := range []review.Config{
		{Model: reviewModel, Timeout: reviewTimeout},
		{Skill: reviewSkill, Timeout: reviewTimeout},
		{Skill: reviewSkill, Model: reviewModel},
	} {
		t.Run("incomplete_settings_start_nothing", func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			s := newSetup(rr, newForge())
			s.cfg = cfg
			if _, err := s.reviewer().Review(context.Background(), request()); !errors.Is(err, runtime.ErrInvalidSpec) {
				t.Errorf("err = %v, want ErrInvalidSpec", err)
			}
			if len(rr.Calls()) != 0 {
				t.Errorf("ran %q for incomplete settings", rr.Calls())
			}
		})
	}
	t.Run("PR_read_fails_before_any_git", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		f := newForge()
		f.prErr = forge.ErrNetwork
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrNetwork", err)
		}
		if len(rr.Calls()) != 0 {
			t.Errorf("git ran for an unreadable PR: %q", rr.Calls())
		}
	})
	for _, tc := range []struct {
		name string
		mut  func(*forge.PR)
		want error
	}{
		{"no_head_sha", func(p *forge.PR) { p.HeadSHA = "" }, review.ErrUnreadable},
		{"odd_head_sha", func(p *forge.PR) { p.HeadSHA = "--upload-pack=x" }, review.ErrUnreadable},
		{"no_head_branch", func(p *forge.PR) { p.HeadBranch = "" }, review.ErrUnreadable},
		{"no_base_branch", func(p *forge.PR) { p.BaseBranch = "" }, review.ErrUnreadable},
		{"option_base", func(p *forge.PR) { p.BaseBranch = "-x" }, review.ErrUnreadable},
		{"option_branch", func(p *forge.PR) { p.HeadBranch = "-x" }, review.ErrUnreadable},
		{"merged", func(p *forge.PR) { p.State = forge.StateMerged }, forge.ErrNotOpen},
	} {
		t.Run("PR_"+tc.name+"_is_refused", func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			f := newForge()
			tc.mut(&f.pr)
			_, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if len(rr.Calls()) != 0 {
				t.Errorf("git ran: %q", rr.Calls())
			}
		})
	}
	t.Run("comments_unreadable_before_the_run_start_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		f := newForge()
		f.commentsErr = forge.ErrUnreadable
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
		if len(rr.Calls()) != 0 {
			t.Errorf("git ran although the comments before the run were unreadable: %q", rr.Calls())
		}
	})
	t.Run("OC-3_comments_unreadable_after_the_run_is_an_error_and_removes_the_worktree", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil)
		f.commentsErr, f.commentsErrFrom = forge.ErrUnreadable, 1
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
		rr.Done()
		if len(f.posted()) != 0 {
			t.Errorf("an unreadable review posted %+v", f.posted())
		}
	})
	t.Run("OC-3_worktree_add_fails_without_a_run", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{ExitCode: 128, Stderr: "fatal: already exists"})
		_, err := newSetup(rr, newForge()).reviewer().Review(context.Background(), request())
		if err == nil || !strings.Contains(err.Error(), "worktree remove --force") {
			t.Errorf("err = %v, want the cleanup hint", err)
		}
		rr.Done()
	})
	t.Run("OC-3_failed_removal_is_an_error", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
		rr.Expect(removeArgv, testutil.Reply{ExitCode: 1, Stderr: "locked"})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err == nil {
			t.Error("Review succeeded although the worktree stayed")
		}
		rr.Done()
	})
	t.Run("post_status_fails", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		f.postErr = forge.ErrNetwork
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrNetwork", err)
		}
	})
	t.Run("cancelled_review_still_removes_the_worktree", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect(removeArgv, testutil.Reply{})
		h := hangingClaude{RecordingRunner: rr, started: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		go func() {
			_, err := newSetup(h, newForge()).reviewer().Review(ctx, request())
			errc <- err
		}()
		<-h.started
		cancel()
		if err := <-errc; !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
		rr.Done()
	})
}

func TestReviewRetry(t *testing.T) {
	t.Run("QL-12_the_result_carries_the_findings", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, commentWith(oneFinding))})
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		want := []model.Finding{wantFinding}
		if diff := cmp.Diff(want, got.Findings); diff != "" {
			t.Errorf("findings (-want +got):\n%s", diff)
		}
	})

	t.Run("QL-13_a_missing_findings_block_is_retried_once_with_a_correction_note", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, noBlockBody)}, []forge.Comment{comment(9, readyBody)})
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.Ready {
			t.Fatalf("Review = %+v, %v; want ready on the retry", got, err)
		}
		rr.Done()
		second := string(rr.Calls()[5].Stdin)
		if !strings.Contains(second, review.CorrectionNote) || !strings.Contains(second, review.FindingsFence) {
			t.Errorf("retry prompt does not name the findings block: %q", second)
		}
	})

	t.Run("OC-5_missing_verdict_is_retried_once_with_a_correction_note", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, "## PR quality review\n- fine")},
			[]forge.Comment{comment(9, readyBody)})
		s := newSetup(rr, f)
		got, err := s.reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.Ready {
			t.Fatalf("Review = %+v, %v; want ready on the retry", got, err)
		}
		rr.Done()
		first, second := string(rr.Calls()[4].Stdin), string(rr.Calls()[5].Stdin)
		if strings.Contains(first, review.CorrectionNote) || !strings.Contains(second, review.CorrectionNote) {
			t.Errorf("correction note only belongs to the retry:\nfirst %q\nsecond %q", first, second)
		}
		if !strings.Contains(second, "no merge readiness verdict") {
			t.Errorf("retry prompt does not say what was wrong: %q", second)
		}
		ev := s.events.all()
		want := []model.TokenUsage{{Project: project, TaskID: reqTask, RunID: reqRun, Model: reviewModel,
			Phase: model.PhaseReview, Label: "review of acme/widget#42 (whole)",
			TokenCount: model.TokenCount{Input: 200, CacheCreation: 6, CacheRead: 14, Output: 40}}}
		if diff := cmp.Diff(want, ev); diff != "" {
			t.Errorf("usage (-want +got):\n%s", diff)
		}
		if got.Usage.Total() != 260 {
			t.Errorf("usage = %+v, want both tries", got.Usage)
		}
	})
	t.Run("OC-14_no_comment_is_retried_once_with_a_correction_note", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge([]forge.Comment{comment(1, "lgtm")}, []forge.Comment{comment(1, "lgtm")},
			[]forge.Comment{comment(1, "lgtm"), comment(9, readyBody)})
		s := newSetup(rr, f)
		got, err := s.reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.Ready || got.CommentURL != commentURL {
			t.Fatalf("Review = %+v, %v; want ready on the retry", got, err)
		}
		rr.Done()
		first, second := string(rr.Calls()[4].Stdin), string(rr.Calls()[5].Stdin)
		if strings.Contains(first, review.CorrectionNote) || !strings.Contains(second, review.CorrectionNote) ||
			!strings.Contains(second, "posted no review comment") {
			t.Errorf("only the retry names the missing comment:\nfirst %q\nsecond %q", first, second)
		}
		if len(f.posted()) != 1 {
			t.Errorf("statuses = %+v, want one from the retry", f.posted())
		}
	})
	t.Run("usage_event_on_a_failed_review_has_no_review_text", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		s := newSetup(rr, newForge([]forge.Comment{comment(1, "secret finding")}))
		if _, err := s.reviewer().Review(context.Background(), request()); !errors.Is(err, review.ErrNoComment) {
			t.Fatalf("err = %v, want ErrNoComment", err)
		}
		ev := s.events.all()
		if len(ev) != 1 || ev[0].Phase != model.PhaseReview || strings.Contains(ev[0].Label, "secret") ||
			strings.Contains(ev[0].Label, "posted") {
			t.Errorf("usage = %+v, want one review usage without contents", ev)
		}
	})
	t.Run("event_append_failure_is_an_error", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		s := newSetup(rr, newForge(nil, []forge.Comment{comment(9, readyBody)}))
		s.events.err = errors.New("disk full")
		if _, err := s.reviewer().Review(context.Background(), request()); err == nil {
			t.Error("Review succeeded although the usage was not recorded")
		}
	})
}

// TestReviewD5HeadOnly: a review counts only for the head it saw (concept D5).
func TestReviewD5HeadOnly(t *testing.T) {
	rr := testutil.NewRecordingRunner(t)
	scriptOK(rr, testutil.Reply{Stdout: okJSON})
	f := newForge(nil, []forge.Comment{comment(9, readyBody)})
	if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
		t.Fatalf("Review: %v", err)
	}
	if r := headGate(t, f); !r.Verdict.IsGreen() {
		t.Fatalf("gate on the reviewed head = %s, want GREEN", r)
	}
	f.push(newSHA)
	r := headGate(t, f)
	if r.Verdict != gate.Red || !strings.Contains(r.String(), "no review for head "+newSHA) {
		t.Errorf("gate after a push = %s, want RED no review for head %s", r, newSHA)
	}
	for _, st := range f.posted() {
		if st.SHA != headSHA {
			t.Errorf("status on %s, want only the reviewed head %s", st.SHA, headSHA)
		}
	}
}

const plainBody = "## PR quality review\n- ok\n\nMerge readiness: Ready"

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		body string
		want review.Verdict
		text string
	}{
		{"OC-5_plain", plainBody, review.Ready,
			plainBody},
		{"OC-5_preamble_is_dropped", "Here is my review.\n\n## PR quality review\n- ok\nMerge readiness: ready",
			review.Ready, plainBody},
		{"OC-39_a_preamble_on_the_header_line_is_dropped", "Here is my review: ## PR quality review\n- ok\nMerge readiness: ready",
			review.Ready, plainBody},
		{"OC-5_fences_are_dropped", "```markdown\n## PR quality review of #42\n- ok\n```\nMerge readiness: Not ready",
			review.NotReady, "## PR quality review of #42\n- ok\n\nMerge readiness: Not ready"},
		{"OC-5_bold_reworded_not_ready", "**PR quality review**\n- x.go:1 bug\n**Merge readiness:** NOT READY ❌",
			review.NotReady, "## PR quality review\n- x.go:1 bug\n\nMerge readiness: Not ready"},
		{"OC-5_verdict_on_the_next_line", "## PR Quality Review\n### Merge-readiness\n\nReady to merge.",
			review.Ready, "## PR quality review\n\nMerge readiness: Ready"},
		{"OC-5_last_verdict_wins", "## PR quality review\nMerge readiness: ready\n- one more\nMerge readiness: not ready",
			review.NotReady, "## PR quality review\nMerge readiness: ready\n- one more\n\nMerge readiness: Not ready"},
		{"OC-5_template_line_counts_as_not_ready", "## PR quality review\nMerge readiness: ready / not ready",
			review.NotReady, "## PR quality review\n\nMerge readiness: Not ready"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v, text, err := review.Parse(tc.body)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if v != tc.want {
				t.Errorf("verdict = %q, want %q", v, tc.want)
			}
			if diff := cmp.Diff(tc.text, text); diff != "" {
				t.Errorf("text (-want +got):\n%s", diff)
			}
		})
	}
	for name, body := range map[string]string{
		"OC-5_empty":                   "",
		"OC-5_no_header":               "- ok\nMerge readiness: Ready",
		"OC-5_header_mid_line":         "See the PR quality review below.\nMerge readiness: Ready",
		"OC-5_no_verdict":              "## PR quality review\n- ok",
		"OC-5_verdict_before_header":   "Merge readiness: Ready\n## PR quality review\n- ok",
		"OC-5_label_without_a_verdict": "## PR quality review\nMerge readiness:\n\nsee above",
	} {
		t.Run(name+"_is_unreadable", func(t *testing.T) {
			if v, _, err := review.Parse(body); !errors.Is(err, review.ErrUnreadable) {
				t.Errorf("Parse = %q, %v; want ErrUnreadable", v, err)
			}
		})
	}
}

func TestOpenBlockersAndSubheadings(t *testing.T) {
	t.Run("GH-10_none_is_no_blocker_and_the_heading_is_dropped", func(t *testing.T) {
		if got := review.OpenBlockers("## R\n### Blockers\nNone\n\nMerge readiness: Ready"); got != "" {
			t.Errorf("OpenBlockers = %q, want empty", got)
		}
		if got := review.OpenBlockers("## R\n### Blockers\n- fix X\n\nMerge readiness: Not ready"); got != "fix X" {
			t.Errorf("OpenBlockers = %q, want %q", got, "fix X")
		}
	})
	t.Run("GH-10_findings_keep_their_subheadings", func(t *testing.T) {
		c := forge.Comment{Body: "## PR quality review\n### Summary\nS\n### Findings\n#### Docs\nD-1\n### Blockers\n- B-1\n\nMerge readiness: Not ready"}
		got, err := review.LatestText([]forge.Comment{c})
		if err != nil || !strings.Contains(got, "### Findings\n#### Docs\nD-1") || strings.Index(got, "B-1") > strings.Index(got, "D-1") {
			t.Errorf("LatestText = %q, %v", got, err)
		}
	})
}

func TestLatestText(t *testing.T) {
	c := func(body string) forge.Comment { return forge.Comment{Body: body} }
	t.Run("GH-10_the_nudge_carries_every_blocker_of_a_long_review", func(t *testing.T) {
		var blockers []string
		for i := 0; i < 5; i++ {
			blockers = append(blockers, fmt.Sprintf("- BLOCKER-%d must change", i))
		}
		long := "## PR quality review\n\n### Summary\n" + strings.Repeat("word ", 760) + "\n\n### Findings\n- FINDING-A minor\n\n" +
			"### Blockers\n" + strings.Join(blockers, "\n") + "\n\nMerge readiness: Not ready"
		got, err := review.LatestText([]forge.Comment{c(readyBody), c("thanks"), c(long), c("lgtm")})
		if err != nil || !strings.HasPrefix(got, "## PR quality review") {
			t.Fatalf("LatestText = %q, %v; want the long review", got, err)
		}
		for i := range blockers {
			if !strings.Contains(got, fmt.Sprintf("BLOCKER-%d", i)) {
				t.Errorf("nudge lacks BLOCKER-%d", i)
			}
		}
		if bi, fi, si := strings.Index(got, "BLOCKER-0"), strings.Index(got, "FINDING-A"), strings.Index(got, "word word"); bi >= fi || fi >= si {
			t.Errorf("order blockers %d, findings %d, summary %d; want blockers, findings, rest", bi, fi, si)
		}
		if !strings.HasSuffix(got, "Merge readiness: Not ready") {
			t.Errorf("nudge %q does not end with the verdict", got[len(got)-40:])
		}
		if ob := review.OpenBlockers(got); strings.Contains(ob, "FINDING-A") || !strings.Contains(ob, "BLOCKER-4") {
			t.Errorf("OpenBlockers = %q; want the blockers only", ob)
		}
	})
	t.Run("GH-10_no_review_comment_is_unreadable", func(t *testing.T) {
		if _, err := review.LatestText([]forge.Comment{c("thanks"), c("")}); !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("err = %v, want review.ErrUnreadable", err)
		}
	})
}

// see SCENARIOS OC-13
func TestReviewNotSettled(t *testing.T) {
	ci := func(state forge.CheckState) []forge.Check {
		return []forge.Check{{Name: "ci", State: forge.CheckSuccess, UpdatedAt: start},
			{Name: "render", State: state, UpdatedAt: start}}
	}
	tests := []struct {
		name string
		head string
		ci   []forge.Check
		want string
	}{
		{"OC-13_a_moved_head_reviews_nothing", newSHA, nil, "head " + headSHA},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			f := newForge(nil, []forge.Comment{comment(9, readyBody)})
			f.ci = tc.ci
			req := request()
			req.Head = tc.head
			_, err := newSetup(rr, f).reviewer().Review(context.Background(), req)
			if !errors.Is(err, review.ErrNotSettled) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want ErrNotSettled naming %q", err, tc.want)
			}
			rr.Done()
			if len(rr.Calls()) != 0 || len(f.posted()) != 0 {
				t.Errorf("calls %v, statuses %+v; want none before the checks are green", rr.Calls(), f.posted())
			}
		})
	}
	t.Run("OC-13_a_skipped_check_counts_as_green", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		f.ci = ci(forge.CheckSkipped)
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
	})
	t.Run("OC-13_a_request_without_a_head_is_invalid", func(t *testing.T) {
		req := request()
		req.Head = ""
		_, err := newSetup(testutil.NewRecordingRunner(t), newForge()).reviewer().Review(context.Background(), req)
		if !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("err = %v, want ErrInvalidSpec", err)
		}
	})
}

// see SCENARIOS OC-40
func TestReviewParallel(t *testing.T) {
	pendingCI := []forge.Check{{Name: "ci", State: forge.CheckPending, UpdatedAt: start}}
	tests := []struct {
		name string
		ci   []forge.Check
	}{
		{"OC-40_a_pending_check_is_reviewed", pendingCI},
		{"OC-40_a_head_without_CI_is_reviewed", []forge.Check{{Name: scope.Context, State: forge.CheckSuccess, UpdatedAt: start}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			scriptOK(rr, testutil.Reply{Stdout: okJSON})
			f := newForge(nil, []forge.Comment{comment(9, readyBody)})
			f.ci = tc.ci
			if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
				t.Fatalf("Review: %v", err)
			}
			rr.Done()
		})
	}
	t.Run("OC-40_a_moved_head_is_still_refused", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		f.ci = pendingCI
		req := request()
		req.Head = newSHA
		_, err := newSetup(rr, f).reviewer().Review(context.Background(), req)
		if !errors.Is(err, review.ErrNotSettled) {
			t.Errorf("err = %v, want ErrNotSettled", err)
		}
		rr.Done()
		if len(rr.Calls()) != 0 || len(f.posted()) != 0 {
			t.Errorf("calls %v, statuses %+v; want none on a moved head", rr.Calls(), f.posted())
		}
	})
}

// forkedJSON is claude's answer to a skill that runs in a forked context: the main loop's usage is all zero and the
// tokens stand in modelUsage only.
const forkedJSON = `{"is_error":false,"result":"review posted","usage":{"input_tokens":0,"output_tokens":0,` +
	`"cache_creation_input_tokens":0,"cache_read_input_tokens":0},"modelUsage":{` +
	`"sonnet":{"inputTokens":90,"outputTokens":15,"cacheCreationInputTokens":3,"cacheReadInputTokens":5},` +
	`"haiku":{"inputTokens":10,"outputTokens":5,"cacheCreationInputTokens":0,"cacheReadInputTokens":2}}}`

// noUsageJSON is an answer without any usage reading.
const noUsageJSON = `{"is_error":false,"result":"review posted"}`

// see SCENARIOS SF-93, SF-94, SF-95, SF-96, SF-97
func TestReviewLedgerRow(t *testing.T) {
	oneRun := model.TokenCount{Input: 100, CacheCreation: 3, CacheRead: 7, Output: 20}
	twoRuns := oneRun.Add(oneRun)
	ready := func() *fakeForge { return newForge(nil, []forge.Comment{comment(9, readyBody)}) }
	corrected := func() *fakeForge {
		return newForge(nil, []forge.Comment{comment(9, "## PR quality review\n- fine")},
			[]forge.Comment{comment(9, readyBody)})
	}
	incremental := func(rr *testutil.RecordingRunner, claude ...testutil.Reply) {
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(sinceAncestorArgv, testutil.Reply{})
		rr.Expect(sinceDiffArgv, testutil.Reply{Stdout: sinceFiles})
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect(claudeArgv, claude[0])
		rr.Expect(removeArgv, testutil.Reply{})
	}
	releaseFails := func(rr *testutil.RecordingRunner, claude ...testutil.Reply) {
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect(claudeArgv, claude[0])
		rr.Expect(removeArgv, testutil.Reply{ExitCode: 128, Stderr: "fatal: locked"})
	}
	ok, forked, noUsage := testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: forkedJSON}, testutil.Reply{Stdout: noUsageJSON}
	exit := testutil.Reply{Stderr: "boom", ExitCode: 1}
	tests := []struct {
		name    string
		script  func(rr *testutil.RecordingRunner, claude ...testutil.Reply)
		claude  []testutil.Reply
		forge   func() *fakeForge
		req     review.Request
		postErr error
		count   model.TokenCount
		missing int
		fails   bool
		kind    model.ReviewKind
	}{
		{name: "SF-93_a_review_with_a_usage_reading_books_its_tokens_under_phase_review", claude: []testutil.Reply{ok},
			count: oneRun},
		{name: "SF-93_a_review_skill_in_a_forked_context_books_the_tokens_of_modelUsage",
			claude: []testutil.Reply{forked}, count: oneRun},
		{name: "SF-93_an_incremental_review_of_a_later_round_books_its_row", script: incremental,
			claude: []testutil.Reply{forked}, forge: func() *fakeForge { return notReadyParent(forge.StatusFailure) },
			req: sinceRequest(), count: oneRun, kind: model.ReviewFixDiff},
		{name: "SF-94_a_review_without_a_reading_books_a_missing_row", claude: []testutil.Reply{noUsage}, missing: 1},
		{name: "SF-95_a_review_with_a_retry_books_one_row_with_the_sum", claude: []testutil.Reply{forked, ok},
			forge: corrected, count: twoRuns},
		{name: "SF-95_a_try_without_a_reading_does_not_mark_the_sum_missing", claude: []testutil.Reply{noUsage, ok},
			forge: corrected, count: oneRun},
		{name: "SF-96_a_review_that_fails_after_the_model_ran_still_books_its_row", claude: []testutil.Reply{ok, ok},
			forge: func() *fakeForge { return newForge(nil) }, count: twoRuns, fails: true},
		{name: "SF-96_a_model_run_that_exits_non_zero_books_a_missing_row", claude: []testutil.Reply{exit}, missing: 1,
			fails: true},
		{name: "SF-96_a_model_run_that_times_out_books_a_missing_row", missing: 1, fails: true,
			claude: []testutil.Reply{{Err: runtime.ErrTimeout}}},
		{name: "SF-96_an_error_answer_with_a_usage_books_its_tokens",
			claude: []testutil.Reply{{Stdout: strings.Replace(okJSON, "false", "true", 1)}}, count: oneRun, fails: true},
		{name: "SF-96_a_retry_that_fails_keeps_the_tokens_of_the_first_try", claude: []testutil.Reply{ok, exit},
			forge: corrected, count: oneRun, fails: true},
		{name: "SF-96_a_status_that_cannot_be_posted_keeps_the_row", claude: []testutil.Reply{ok},
			postErr: errors.New("forge down"), count: oneRun, fails: true},
		{name: "SF-96_a_worktree_that_cannot_be_released_keeps_the_row", script: releaseFails,
			claude: []testutil.Reply{ok}, count: oneRun, fails: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			if tc.script == nil {
				tc.script = scriptOK
			}
			if tc.kind == "" {
				tc.kind = model.ReviewWhole
			}
			tc.script(rr, tc.claude...)
			if tc.forge == nil {
				tc.forge = ready
			}
			f := tc.forge()
			f.postErr = tc.postErr
			if tc.req.Repo == "" {
				tc.req = request()
			}
			s := newSetup(rr, f)
			if _, err := s.reviewer().Review(context.Background(), tc.req); (err != nil) != tc.fails {
				t.Fatalf("Review err = %v, want an error: %t", err, tc.fails)
			}
			rr.Done()
			want := []model.TokenUsage{{Project: project, TaskID: reqTask, RunID: reqRun, Model: reviewModel,
				Phase: model.PhaseReview, Label: "review of acme/widget#42 (" + string(tc.kind) + ")",
				TokenCount: tc.count, Missing: tc.missing}}
			if diff := cmp.Diff(want, s.events.all()); diff != "" {
				t.Errorf("ledger rows (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("SF-96_a_model_that_never_started_books_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Err: runtime.ErrProgramMissing})
		s := newSetup(rr, ready())
		if _, err := s.reviewer().Review(context.Background(), request()); !errors.Is(err, runtime.ErrProgramMissing) {
			t.Fatalf("err = %v, want ErrProgramMissing", err)
		}
		rr.Done()
		if ev := s.events.all(); len(ev) != 0 {
			t.Errorf("ledger rows = %+v, want none", ev)
		}
	})
	t.Run("SF-97_a_ledger_that_cannot_be_written_fails_the_review_with_the_cause", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, forked)
		s := newSetup(rr, ready())
		s.events.err = errors.New("disk full")
		_, err := s.reviewer().Review(context.Background(), request())
		if !errors.Is(err, s.events.err) || !strings.Contains(err.Error(), "record the usage of acme/widget#42") {
			t.Errorf("err = %v, want the ledger's cause", err)
		}
		rr.Done()
	})
}
