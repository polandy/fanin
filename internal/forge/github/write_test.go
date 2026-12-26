package github_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/safego"
)

var (
	squash = forge.MergeRequest{Repo: repo, Number: number, Subject: subject,
		Body: trailerBody, HeadSHA: headSHA}
	mergeArgv = []string{"gh", "pr", "merge", "42", flagRepo, repo, "--squash",
		"--subject", subject, "--body", trailerBody, "--match-head-commit", headSHA}
)

const flagTitle = "--title"

func TestOpen(t *testing.T) {
	req := forge.OpenRequest{Repo: repo, Head: headBranch, Base: baseBranch, Title: title, Body: "why"}
	argv := []string{"gh", "pr", "create", flagRepo, repo, "--head", headBranch, "--base", baseBranch,
		flagTitle, title, flagBodyFile, "-"}
	t.Run("returns_the_number_and_sends_the_body_on_stdin", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "https://github.com/acme/widget/pull/42\n"})
		n, err := c.Open(context.Background(), req)
		if err != nil || n != number {
			t.Fatalf("Open = %d, %v", n, err)
		}
		if got := string(r.Calls()[0].Stdin); got != "why" {
			t.Errorf("stdin = %q, want the body", got)
		}
	})
	t.Run("GH-5_answer_without_pr_url_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "created\n"})
		if n, err := c.Open(context.Background(), req); !errors.Is(err, forge.ErrUnreadable) || n != 0 {
			t.Errorf("Open = %d, %v; want 0, ErrUnreadable", n, err)
		}
	})
	t.Run("missing_head_is_rejected_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		bad := req
		bad.Head = ""
		if _, err := c.Open(context.Background(), bad); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

func TestEnableAutoMerge(t *testing.T) {
	c, r := newClient(t)
	r.Expect([]string{"gh", "pr", "merge", "42", flagRepo, repo, "--squash", "--auto",
		"--subject", subject, "--body", trailerBody, "--match-head-commit", headSHA},
		testutil.Reply{})
	if err := c.EnableAutoMerge(context.Background(), squash); err != nil {
		t.Fatal(err)
	}
	t.Run("request_without_head_sha_is_rejected", func(t *testing.T) {
		bad := squash
		bad.HeadSHA = ""
		if err := c.EnableAutoMerge(context.Background(), bad); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

func TestPostStatus(t *testing.T) {
	st := forge.Status{Repo: repo, SHA: headSHA, Context: reviewContext, State: forge.StatusSuccess,
		Description: "review green"}
	base := []string{"gh", api, flagMethod, "POST", "repos/acme/widget/statuses/" + headSHA,
		"-f", "state=success", "-f", "context=fanin/review", "-f", "description=review green"}
	t.Run("without_target_url", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(base, testutil.Reply{Stdout: "{}"})
		if err := c.PostStatus(context.Background(), st); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("with_target_url", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(append(append([]string{}, base...), "-f", "target_url=https://example.com/r/1"), testutil.Reply{})
		withURL := st
		withURL.TargetURL = "https://example.com/r/1"
		if err := c.PostStatus(context.Background(), withURL); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("unknown_state_is_rejected_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		bad := st
		bad.State = "green"
		if err := c.PostStatus(context.Background(), bad); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
	t.Run("network_failure", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(base, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if err := c.PostStatus(context.Background(), st); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrNetwork", err)
		}
	})
}

func TestDeleteBranch(t *testing.T) {
	argv := []string{"gh", api, flagMethod, "DELETE", "repos/acme/widget/git/refs/heads/feat/widget"}
	t.Run("deletes_the_ref", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{})
		if err := c.DeleteBranch(context.Background(), repo, headBranch); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("gone_branch_is_not_found", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: "gh: Reference does not exist (HTTP 422)"})
		if err := c.DeleteBranch(context.Background(), repo, headBranch); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestSquashMerge(t *testing.T) {
	t.Run("MG-6_open_pr_merges_with_subject_and_trailer_body", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{})
		if err := c.SquashMerge(context.Background(), squash); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("MG-23_a_conflicting_merge_is_ErrNotMergeable_without_the_auth_hint", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: "X Pull request #368 is not mergeable: the merge commit cannot be cleanly created."})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		err := c.SquashMerge(context.Background(), squash)
		if !errors.Is(err, forge.ErrNotMergeable) || errors.Is(err, forge.ErrAuth) || strings.Contains(err.Error(), "gh auth status") {
			t.Errorf("err = %v, want ErrNotMergeable and no auth hint", err)
		}
	})
	t.Run("MG-23_an_auth_failure_on_merge_keeps_the_auth_hint", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: "gh auth login required (HTTP 401)"})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		err := c.SquashMerge(context.Background(), squash)
		if !errors.Is(err, forge.ErrAuth) || errors.Is(err, forge.ErrNotMergeable) || !strings.Contains(err.Error(), "gh auth status") {
			t.Errorf("err = %v, want auth with the hint", err)
		}
	})
	t.Run("MG-20_a_merge_without_a_head_is_ErrNoHead_before_any_gh_call", func(t *testing.T) {
		c, r := newClient(t)
		bad := squash
		bad.HeadSHA = ""
		if err := c.SquashMerge(context.Background(), bad); !errors.Is(err, forge.ErrNoHead) {
			t.Errorf("err = %v, want ErrNoHead", err)
		}
		if n := len(r.Calls()); n != 0 {
			t.Errorf("%d gh calls, want none", n)
		}
	})
	t.Run("MG-6_already_merged_pr_is_not_merged_again", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, withState("MERGED"))})
		if err := c.SquashMerge(context.Background(), squash); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("MG-6_view_without_head_branch_stops_before_the_merge", func(t *testing.T) {
		c, r := newClient(t)
		d := prDoc()
		delete(d, "headRefName")
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
		if err := c.SquashMerge(context.Background(), squash); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
		if n := len(r.Calls()); n != 1 {
			t.Errorf("%d gh calls, want only the view", n)
		}
	})
	t.Run("closed_pr_is_not_open", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, withState("CLOSED"))})
		if err := c.SquashMerge(context.Background(), squash); !errors.Is(err, forge.ErrNotOpen) {
			t.Errorf("err = %v, want ErrNotOpen", err)
		}
	})
	t.Run("MG-6_a_head_that_moved_before_the_merge_is_not_merged", func(t *testing.T) {
		c, r := newClient(t)
		d := prDoc()
		d["headRefOid"] = "fff999"
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
		if err := c.SquashMerge(context.Background(), squash); !errors.Is(err, forge.ErrHeadMoved) {
			t.Errorf("err = %v, want ErrHeadMoved", err)
		}
		if n := len(r.Calls()); n != 1 {
			t.Errorf("%d gh calls, want only the view", n)
		}
	})
	t.Run("MG-6_a_head_the_forge_says_moved_is_not_retried", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1,
			Stderr: "GraphQL: Head branch was modified. Review and try the merge again. (mergePullRequest)"})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		if err := c.SquashMerge(context.Background(), squash); !errors.Is(err, forge.ErrHeadMoved) {
			t.Errorf("err = %v, want ErrHeadMoved", err)
		}
	})
	for _, tc := range []struct {
		name, stderr string
		moved        bool
	}{
		{"MG-6_a_422_for_an_expected_head_sha_mismatch_is_a_moved_head",
			"gh: Expected head sha didn't match current head ref. (HTTP 422)", true},
		{"MG-6_a_422_with_a_typographic_apostrophe_is_a_moved_head",
			"gh: expected head sha didn\u2019t match current head ref. (HTTP 422)", true},
		{"MG-6_another_422_is_a_plain_error", "gh: Validation Failed (HTTP 422)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
			r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: tc.stderr})
			r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
			err := c.SquashMerge(context.Background(), squash)
			if err == nil || !strings.Contains(err.Error(), tc.stderr) {
				t.Fatalf("err = %v, want it to keep %q", err, tc.stderr)
			}
			if got := errors.Is(err, forge.ErrHeadMoved); got != tc.moved {
				t.Errorf("errors.Is(%v, ErrHeadMoved) = %t, want %t", err, got, tc.moved)
			}
		})
	}
	t.Run("MG-6_non_network_failure_is_not_retried", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: "Pull request is not mergeable: the base branch policy prohibits the merge"})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		err := c.SquashMerge(context.Background(), squash)
		if err == nil || errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want a non-network error", err)
		}
	})
}

// runMerge starts SquashMerge on a signalClock and returns the channel its result arrives on.
func runMerge(ctx context.Context, t *testing.T, c *github.Client) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	safego.Go(ctx, slog.Default(), func(ctx context.Context) { done <- c.SquashMerge(ctx, squash) })
	return done
}

// drive advances clk through every wait of the merge until it returns, so a regression fails instead of hanging.
func drive(clk *signalClock, done <-chan error) ([]time.Duration, error) {
	var waits []time.Duration
	for {
		select {
		case d := <-clk.waits:
			waits = append(waits, d)
			clk.Advance(d)
		case err := <-done:
			return waits, err
		}
	}
}

func TestSquashMergeRetries(t *testing.T) {
	netFail := testutil.Reply{ExitCode: 1, Stderr: netStderr}
	t.Run("MG-6_network_failures_retry_at_10_30_60s_and_check_merged_first", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		clk := newSignalClock()
		c := github.New(r, clk, nil)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, netFail)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, netFail)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, netFail)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, netFail)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		waits, err := drive(clk, runMerge(context.Background(), t, c))
		if !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrNetwork after the last retry", err)
		}
		if diff := cmp.Diff([]time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second}, waits); diff != "" {
			t.Errorf("waits (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-6_merged_during_the_wait_ends_without_a_second_merge", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		clk := newSignalClock()
		c := github.New(r, clk, nil)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, netFail)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, withState("MERGED"))})
		waits, err := drive(clk, runMerge(context.Background(), t, c))
		if err != nil || len(waits) != 1 {
			t.Errorf("waits %v err %v, want one wait and success: the PR is merged", waits, err)
		}
	})
	t.Run("MG-6_cancelled_wait_stops_the_retry", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		clk := newSignalClock()
		c := github.New(r, clk, nil)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, netFail)
		ctx, cancel := context.WithCancel(context.Background())
		done := runMerge(ctx, t, c)
		select {
		case <-clk.waits:
			cancel()
		case err := <-done:
			t.Fatalf("merge returned %v without waiting", err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	})
}

func TestPostComment(t *testing.T) {
	argv := []string{"gh", "pr", "comment", "42", flagRepo, repo, flagBodyFile, "-"}
	t.Run("OC-4_posts_the_body_on_stdin_and_returns_the_comment_url", func(t *testing.T) {
		c, r := newClient(t)
		url := "https://github.com/acme/widget/pull/42#issuecomment-9"
		r.Expect(argv, testutil.Reply{Stdout: url + "\n"})
		got, err := c.PostComment(context.Background(), repo, number, "review")
		if err != nil || got != url {
			t.Fatalf("PostComment = %q, %v", got, err)
		}
		if body := string(r.Calls()[0].Stdin); body != "review" {
			t.Errorf("stdin = %q, want the body", body)
		}
	})
	t.Run("OC-4_an_answer_without_a_comment_url_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "ok\n"})
		if _, err := c.PostComment(context.Background(), repo, number, "review"); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("OC-4_an_empty_body_is_rejected_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		if _, err := c.PostComment(context.Background(), repo, number, " "); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

func TestPostsAreScrubbed(t *testing.T) {
	const dirty = "built in /ho" + "me/andy/dev/x on 10." + "0.0.7, see https://github.com/acme/widget/pull/42"
	const clean = "built in <path> on <private-ip>, see https://github.com/acme/widget/pull/42"
	t.Run("FG-1_open_sends_the_scrubbed_body", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect([]string{"gh", "pr", "create", flagRepo, repo, "--head", headBranch, "--base", baseBranch,
			"--title", "fix <home>", flagBodyFile, "-"}, testutil.Reply{Stdout: "https://github.com/acme/widget/pull/42\n"})
		req := forge.OpenRequest{Repo: repo, Head: headBranch, Base: baseBranch, Title: "fix ~/dev/x", Body: dirty}
		if _, err := c.Open(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		if got := string(r.Calls()[0].Stdin); got != clean {
			t.Errorf("stdin = %q, want %q", got, clean)
		}
	})
	t.Run("FG-1_comment_is_scrubbed_with_the_configured_host", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		sc, err := forge.NewScrubber(forge.ScrubConfig{Hosts: []string{"ci.example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		c := github.New(r, clock.NewManual(start), nil, github.WithScrubber(sc))
		r.Expect([]string{"gh", "pr", "comment", "42", flagRepo, repo, flagBodyFile, "-"},
			testutil.Reply{Stdout: "https://github.com/acme/widget/pull/42#issuecomment-9\n"})
		if _, err := c.PostComment(context.Background(), repo, number, "ran on ci.example.com: "+dirty); err != nil {
			t.Fatal(err)
		}
		if got, want := string(r.Calls()[0].Stdin), "ran on <host>: "+clean; got != want {
			t.Errorf("stdin = %q, want %q", got, want)
		}
	})
	t.Run("FG-1_status_description_is_scrubbed", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect([]string{"gh", api, flagMethod, "POST", "repos/acme/widget/statuses/" + headSHA,
			"-f", "state=success", "-f", "context=fanin/review", "-f", "description=" + clean}, testutil.Reply{})
		st := forge.Status{Repo: repo, SHA: headSHA, Context: "fanin/review", State: forge.StatusSuccess, Description: dirty}
		if err := c.PostStatus(context.Background(), st); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSetTitle(t *testing.T) {
	argv := []string{"gh", "pr", "edit", "42", flagRepo, repo, flagTitle, title}
	t.Run("PH-1_edits_the_title_through_gh", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{})
		if err := c.SetTitle(context.Background(), repo, number, title); err != nil {
			t.Fatalf("SetTitle = %v", err)
		}
	})
	t.Run("PH-1_an_empty_title_is_rejected_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		if err := c.SetTitle(context.Background(), repo, number, " "); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

// see SCENARIOS RH-43
func TestSetTextRH43(t *testing.T) {
	const text = "why\n\nCloses: #7"
	edit := []string{"gh", "pr", "edit", "42", flagRepo, repo, "--body-file", "-"}
	for name, tc := range map[string]struct {
		title string
		argv  []string
	}{
		"RH-43_body_and_title_in_one_call": {title, append(slices.Clone(edit), flagTitle, title)},
		"RH-43_no_title_keeps_the_title":   {"", edit},
	} {
		t.Run(name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(tc.argv, testutil.Reply{})
			if err := c.SetText(t.Context(), repo, number, tc.title, text); err != nil {
				t.Fatalf("SetText = %v", err)
			}
			if got := string(r.Calls()[0].Stdin); got != text {
				t.Errorf("stdin = %q, want %q", got, text)
			}
		})
	}
	t.Run("RH-43_a_refused_edit_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(edit, testutil.Reply{ExitCode: 1, Stderr: "HTTP 404: Not Found"})
		if err := c.SetText(t.Context(), repo, number, "", text); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("RH-43_an_empty_body_is_rejected_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		if err := c.SetText(t.Context(), repo, number, title, " "); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

func TestSquashMergeLanded(t *testing.T) {
	junk := strings.Repeat("\x00\x01\xff\xfe blob ", 400)
	t.Run("MG-6_a_failed_merge_exit_on_a_merged_pr_is_success", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: junk})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, withState("MERGED"))})
		if err := c.SquashMerge(context.Background(), squash); err != nil {
			t.Fatalf("err = %v, want nil: the PR is merged", err)
		}
	})
	t.Run("MG-6_a_failed_merge_exit_on_an_open_pr_keeps_a_bounded_printable_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: junk})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		err := c.SquashMerge(context.Background(), squash)
		if err == nil {
			t.Fatal("err = nil, want the merge error: the PR is still open")
		}
		if len(err.Error()) > 1500 {
			t.Errorf("error is %d bytes, want it bounded", len(err.Error()))
		}
		for _, r := range err.Error() {
			if !unicode.IsPrint(r) {
				t.Fatalf("error carries the non-printable rune %q: %q", r, err.Error())
			}
		}
	})
	t.Run("MG-6_an_unreadable_view_after_a_failed_merge_keeps_the_merge_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: "boom"})
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: "view failed"})
		err := c.SquashMerge(context.Background(), squash)
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Errorf("err = %v, want the merge error", err)
		}
	})
}

func TestClosePR(t *testing.T) {
	const why = "Closed by fanin: task t1 ended as canceled without a merge."
	argv := []string{"gh", "pr", "close", "42", flagRepo, repo, "--comment", why}
	t.Run("PC-1_closes_through_gh_with_the_comment_and_without_deleting_the_branch", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{})
		if err := c.ClosePR(context.Background(), repo, number, why); err != nil {
			t.Fatalf("ClosePR = %v", err)
		}
	})
	t.Run("PC-1_an_empty_comment_is_rejected_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		if err := c.ClosePR(context.Background(), repo, number, " "); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}
