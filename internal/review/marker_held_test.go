package review_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// firstBlocker is how a retry prompt names the blocker of notReadyBody.
const firstBlocker = `"id":"B1"`

// noReadyNote is what a retry prompt says after a not ready without a blocker.
const noReadyNote = "a ready verdict now is unreadable"

// bareNotReadyBody is a not ready review that names no blocker.
const bareNotReadyBody = "## PR quality review\n\n- internal/x.go:3 lacks a test.\n\n```fanin-findings\n[]\n```\n\n" +
	"Merge readiness: Not ready"

// markedAt is a late of markedLate that posts body with the marker of the try-th run, and nothing before it.
func markedAt(try int, body string) func(string) []forge.Comment {
	var runs []string
	return func(m string) []forge.Comment {
		if len(runs) == 0 || runs[len(runs)-1] != m {
			runs = append(runs, m)
		}
		if len(runs) < try {
			return nil
		}
		return []forge.Comment{comment(20, strings.Replace(body, "\n", "\n"+runs[try-1]+"\n", 1))}
	}
}

// see SCENARIOS OC-73, OC-82
func TestUnmarkedOwnCommentOnlyHoldsOC82(t *testing.T) {
	for name, tc := range map[string]struct {
		first  forge.Comment
		markAt int
		second string
		want   review.Verdict
		prompt string // the retry prompt carries it
	}{
		"OC-82_not_ready_without_marker_then_marked_ready_is_not_ready": {
			first: comment(9, notReadyBody), markAt: 2, second: readyBody, want: review.NotReady, prompt: firstBlocker},
		"OC-82_a_bare_not_ready_without_marker_then_marked_ready_is_not_ready": {
			first: comment(9, bareNotReadyBody), markAt: 2, second: readyBody, want: review.NotReady,
			prompt: noReadyNote},
		"OC-82_not_ready_without_marker_next_to_a_marked_ready_is_not_ready": {
			first: comment(9, notReadyBody), markAt: 1, second: readyBody, want: review.NotReady, prompt: firstBlocker},
		"OC-82_not_ready_without_marker_then_marked_not_ready_is_not_ready": {
			first: comment(9, notReadyBody), markAt: 2, second: notReadyBody, want: review.NotReady, prompt: firstBlocker},
		"OC-82_an_unlabelled_not_ready_next_to_a_marked_ready_holds": {
			first: comment(9, "**Verdict:** Not ready\n\n- x.go:3 is wrong"), markAt: 1, second: readyBody, want: review.NotReady,
			prompt: noReadyNote},
		"OC-82_a_review_whose_text_says_not_ready_holds": {
			first: comment(9, "## PR quality review\n\nThis PR is not ready."), markAt: 1, second: readyBody, want: review.NotReady,
			prompt: noReadyNote},
		"OC-82_a_not_ready_below_a_fence_that_never_closes_holds": {
			first:  comment(9, "## PR quality review\n\n```fanin-findings\n[]\n\nMerge readiness: Not ready"),
			markAt: 1, second: readyBody, want: review.NotReady, prompt: noReadyNote},
		"OC-82_a_not_ready_below_an_open_fence_after_a_ready_holds": {
			first:  comment(9, noBlockBody+"\n\n```fanin-findings\n[]\n\nMerge readiness: Not ready"),
			markAt: 1, second: readyBody, want: review.NotReady, prompt: noReadyNote},
		"OC-82_a_review_that_is_not_yet_ready_holds": {
			first:  comment(9, "## PR quality review\n\nCorrection: x.go:3 loses data. This PR is not yet ready."),
			markAt: 1, second: readyBody, want: review.NotReady, prompt: noReadyNote},
		"OC-82_a_review_with_an_unknown_verdict_holds": {
			first:  comment(9, "## PR quality review\n\nMerge readiness: blocked"),
			markAt: 1, second: readyBody, want: review.NotReady, prompt: noReadyNote},
		"OC-82_a_review_without_a_verdict_holds": {
			first:  comment(9, "## PR quality review\n\nDo not merge."),
			markAt: 1, second: readyBody, want: review.NotReady, prompt: noReadyNote},
		"OC-82_a_not_ready_with_a_ready_in_its_open_block_holds": {
			first: comment(9, flipBody), markAt: 1, second: readyBody, want: review.NotReady, prompt: noReadyNote},
		"OC-82_a_ready_only_in_an_open_block_holds": {
			first: comment(9, openReadyBody), markAt: 1, second: readyBody, want: review.NotReady, prompt: noReadyNote},
		"OC-82_a_ready_with_a_malformed_blocker_block_holds": {
			first: comment(9, badBlockersBody), markAt: 1, second: readyBody, want: review.NotReady, prompt: noReadyNote},
		"OC-82_a_second_ready_without_the_marker_holds_nothing": {
			first: comment(9, readyBody), markAt: 1, second: readyBody, want: review.Ready},
		"OC-82_a_quoted_verdict_with_a_reply_holds_nothing": {
			first: comment(9, "> Verdict: Not ready\n\nFixed the not ready part."), markAt: 1, second: readyBody, want: review.Ready},
		"OC-82_a_plain_comment_without_marker_holds_nothing": {
			first: comment(9, "Pushed the fix."), markAt: 2, second: readyBody, want: review.Ready},
		"OC-82_not_ready_of_another_login_holds_nothing": {
			first: by("stranger", comment(9, notReadyBody)), markAt: 1, second: readyBody, want: review.Ready},
		"OC-82_not_ready_of_an_app_holds_nothing": {
			first: byApp(comment(9, notReadyBody)), markAt: 1, second: readyBody, want: review.Ready},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(old) })
			rr := testutil.NewRecordingRunner(t)
			replies := []testutil.Reply{{Stdout: okJSON}}
			if tc.markAt == 2 || tc.prompt != "" {
				replies = append(replies, testutil.Reply{Stdout: okJSON})
			}
			scriptOK(rr, replies...)
			f := newForge(nil, []forge.Comment{tc.first})
			f.noMarks = true
			got, err := newSetup(rr, f).reviewerOn(markedLate{f, markedAt(tc.markAt, tc.second)}).
				Review(context.Background(), request())
			rr.Done()
			if err != nil || got.Verdict != tc.want {
				t.Fatalf("Review = %q, %v; want verdict %q", got.Verdict, err, tc.want)
			}
			if green := headGate(t, f).Verdict == gate.Green; green != (tc.want == review.Ready) {
				t.Errorf("gate green = %t for verdict %q", green, tc.want)
			}
			if held := strings.Contains(logs.String(), review.UnmarkedHeld); held != (tc.prompt != "") {
				t.Errorf("logged as held = %t: %s", held, logs.String())
			}
			if strings.Contains(logs.String(), "fanin-review-run") {
				t.Errorf("the marker is in the log: %s", logs.String())
			}
			if tc.prompt != "" && !strings.Contains(promptOf(t, rr, 1), tc.prompt) {
				t.Errorf("the retry prompt lacks %q:\n%s", tc.prompt, promptOf(t, rr, 1))
			}
		})
	}

	t.Run("OC-73_a_marked_not_ready_without_a_blocker_block_is_not_corrected_to_ready", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, bareNotReadyBody)},
			[]forge.Comment{comment(9, bareNotReadyBody), comment(10, readyBody)})
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.NotReady || headGate(t, f).Verdict != gate.Red {
			t.Errorf("Review = %q, %v; want not ready and a red gate", got.Verdict, err)
		}
	})
}

// followUpOf is a ready review whose one blocker is a follow-up with status.
func followUpOf(status model.BlockerStatus) string {
	b := strings.NewReplacer(`"must-fix"`, `"follow-up"`, `"open"`, `"`+string(status)+`"`, `"B1"`, `"B7"`).Replace(openBlocker)
	return strings.Replace(readyBody, "Merge readiness", "```fanin-blockers\n["+b+"]\n```\n\nMerge readiness", 1)
}

// see SCENARIOS OC-82
func TestUntrustedCommentQueuesNoFollowUpOC82(t *testing.T) {
	copied := func(body string) func(string) []forge.Comment {
		var first string
		return func(m string) []forge.Comment {
			if first == "" {
				first = m
			}
			return []forge.Comment{comment(20, strings.Replace(body, "\n", "\n"+first+"\n", 1))}
		}
	}
	unmarked := func(body string) func(string) []forge.Comment {
		return func(string) []forge.Comment { return []forge.Comment{comment(20, body)} }
	}
	for name, tc := range map[string]struct {
		late     func(string) []forge.Comment
		own      string // the reviewer's marked comment
		tries    int
		verdict  review.Verdict
		standing int
	}{
		"OC-82_an_open_follow_up_without_the_marker":  {unmarked(followUpOf(model.BlockerOpen)), readyBody, 1, review.Ready, 0},
		"OC-82_a_done_follow_up_without_the_marker":   {unmarked(followUpOf(model.BlockerDone)), readyBody, 1, review.Ready, 0},
		"OC-82_a_follow_up_under_a_copied_marker":     {copied(followUpOf(model.BlockerOpen)), readyBody, 2, review.Ready, 0},
		"OC-82_a_late_must_fix_without_the_marker":    {unmarked(notReadyBody), notReadyBody, 1, review.NotReady, 1},
		"OC-82_a_late_must_fix_under_a_copied_marker": {copied(notReadyBody), notReadyBody, 2, review.NotReady, 1},
	} {
		t.Run(name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			replies := []testutil.Reply{{Stdout: okJSON}}
			posts := [][]forge.Comment{nil, {comment(9, tc.own)}}
			if tc.tries == 2 {
				replies, posts = append(replies, replies[0]), append(posts, []forge.Comment{comment(9, tc.own+"\n")})
			}
			scriptOK(rr, replies...)
			f := newForge(posts...)
			got, err := newSetup(rr, f).reviewerOn(markedLate{f, tc.late}).Review(context.Background(), request())
			if err != nil || got.Verdict != tc.verdict {
				t.Fatalf("Review = %q, %v; want %q", got.Verdict, err, tc.verdict)
			}
			rr.Done()
			out := ledger.Apply(nil, model.BlockerProgress{Rounds: 1}, got.Blockers)
			if len(out.FollowUps) != 0 || len(out.Ledger) != tc.standing {
				t.Errorf("follow-ups = %+v, ledger = %+v; want no follow-up and %d blockers", out.FollowUps, out.Ledger,
					tc.standing)
			}
		})
	}
}
