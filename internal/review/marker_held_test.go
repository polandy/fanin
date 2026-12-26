package review_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// firstBlocker is how a retry prompt names the blocker of notReadyBody.
const firstBlocker = `"id":"B1"`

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
		want   review.Verdict // empty is no verdict
		prompt string         // the retry prompt carries it
	}{
		"OC-82_not_ready_without_marker_then_marked_ready_is_no_verdict": {
			first: comment(9, notReadyBody), markAt: 2, second: readyBody, prompt: firstBlocker},
		"OC-82_a_bare_not_ready_without_marker_then_marked_ready_is_no_verdict": {
			first: comment(9, bareNotReadyBody), markAt: 2, second: readyBody, prompt: "a ready verdict now is unreadable"},
		"OC-82_not_ready_without_marker_next_to_a_marked_ready_is_no_verdict": {
			first: comment(9, notReadyBody), markAt: 1, second: readyBody, prompt: firstBlocker},
		"OC-82_not_ready_without_marker_then_marked_not_ready_is_not_ready": {
			first: comment(9, notReadyBody), markAt: 2, second: notReadyBody, want: review.NotReady, prompt: firstBlocker},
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
			if tc.markAt == 2 || tc.want == "" {
				replies = append(replies, testutil.Reply{Stdout: okJSON})
			}
			scriptOK(rr, replies...)
			f := newForge(nil, []forge.Comment{tc.first})
			f.noMarks = true
			got, err := newSetup(rr, f).reviewerOn(markedLate{f, markedAt(tc.markAt, tc.second)}).
				Review(context.Background(), request())
			rr.Done()
			if tc.want == "" && !errors.Is(err, review.ErrUnreadable) || tc.want != "" && err != nil || got.Verdict != tc.want {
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

	t.Run("OC-73_a_marked_first_answer_is_not_read_again_as_an_unmarked_one", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, bareNotReadyBody)},
			[]forge.Comment{comment(9, bareNotReadyBody), comment(10, readyBody)})
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.Ready {
			t.Errorf("Review = %q, %v; want the corrected ready, as before", got.Verdict, err)
		}
	})
}
