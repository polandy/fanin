package review_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
)

// The raw JSON impacts of the retry cases.
const (
	rawSecurity = `"security"`
	rawWrong    = `"wrong-behaviour"`
)

// minorOf is openOf downgraded to minor, the explicit answer a correction retry may give.
func minorOf(id string, class model.BlockerClass, impact string) string {
	return strings.Replace(openOf(id, class, impact), `"status":"open"`, `"status":"minor"`, 1)
}

// captureLog sends the default logger to the returned buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &logs
}

// TestCorrectionRetryKeepsBlockersOC73 covers SCENARIOS OC-73: the correction retry never loses a blocker of the
// first answer; only an explicit answer makes one without a kind minor.
func TestCorrectionRetryKeepsBlockersOC73(t *testing.T) {
	const (
		mustFix  = model.BlockerMustFix
		critical = model.BlockerCritical
	)
	noKind := openOf("B7", mustFix, "")
	refused := []struct {
		name, first, second, verdict string
		// lost is the blocker the error and the log name.
		lost string
	}{
		{"an_omitted_must_fix_without_a_kind", noKind, "", kindReady, "B7"},
		{"an_omitted_critical_without_a_kind", openOf("B1", critical, ""), "", kindReady, "B1"},
		{"an_omitted_critical_security_blocker_next_to_one_without_a_kind",
			openOf("B1", critical, rawSecurity) + "," + noKind, minorOf("B7", mustFix, ""), kindReady, "B1"},
		{"an_omitted_wrong_behaviour_blocker_next_to_one_without_a_kind",
			openOf("B1", mustFix, rawWrong) + "," + noKind, minorOf("B7", mustFix, ""), kindReady, "B1"},
		{"an_omitted_owner_decision_next_to_one_without_a_kind",
			openOf("B1", model.BlockerOwnerDecision, "") + "," + noKind, minorOf("B7", mustFix, ""), kindReady, "B1"},
		{"an_omission_in_an_answer_that_stays_not_ready",
			openOf("B1", mustFix, rawWrong) + "," + noKind, openOf("B7", mustFix, rawWrong), kindNotReady, "B1"},
		{"a_downgraded_critical", openOf("B1", critical, ""), minorOf("B1", critical, ""), kindReady, "B1"},
		{"a_critical_reclassified_and_downgraded", openOf("B1", critical, ""), minorOf("B1", mustFix, ""), kindReady, "B1"},
		{"a_critical_reclassified_as_must_fix", openOf("B1", critical, ""), openOf("B1", mustFix, rawWrong), kindNotReady, "B1"},
		{"a_downgraded_security_blocker", openOf("B1", mustFix, rawSecurity) + "," + noKind,
			minorOf("B1", mustFix, rawSecurity) + "," + minorOf("B7", mustFix, ""), kindReady, "B1"},
		{"a_downgrade_that_calls_itself_security", noKind, minorOf("B7", mustFix, rawSecurity), kindReady, "B7"},
		{"a_downgraded_unknown_security_kind", openOf("B7", mustFix, `"Security-hole"`), minorOf("B7", mustFix, ""), kindReady, "B7"},
		{"a_downgraded_blocker_with_a_kind", openOf("B1", mustFix, rawWrong) + "," + noKind,
			minorOf("B1", mustFix, rawWrong) + "," + minorOf("B7", mustFix, ""), kindReady, "B1"},
		{"a_blocker_turned_done", noKind, strings.Replace(noKind, `"open"`, `"done"`, 1), kindReady, "B7"},
		{"a_blocker_turned_follow_up", noKind, openOf("B7", model.BlockerFollowUp, rawWrong), kindReady, "B7"},
	}
	for _, tt := range refused {
		t.Run("OC-73_"+tt.name+"_is_unreadable_and_logged", func(t *testing.T) {
			logs := captureLog(t)
			got, _, err := runReview(t, request(), withBlockers("["+tt.first+"]", kindNotReady),
				withBlockers("["+tt.second+"]", tt.verdict))
			if !errors.Is(err, review.ErrUnreadable) || got.Verdict == review.Ready {
				t.Fatalf("Review = %+v, %v; want ErrUnreadable, never ready", got, err)
			}
			if !strings.Contains(err.Error(), tt.lost) || !strings.Contains(logs.String(), tt.lost) {
				t.Errorf("error %q and log %q; want both to name %s", err, logs.String(), tt.lost)
			}
		})
	}
	t.Run("OC-73_a_ready_retry_without_a_blocker_block_is_unreadable", func(t *testing.T) {
		got, _, err := runReview(t, request(), withBlockers("["+noKind+"]", kindNotReady), readyBody)
		if !errors.Is(err, review.ErrUnreadable) || got.Verdict == review.Ready {
			t.Errorf("Review = %+v, %v; want ErrUnreadable", got, err)
		}
	})
	t.Run("OC-73_a_retry_for_another_reason_keeps_the_blockers_too", func(t *testing.T) {
		first := strings.Replace(withBlockers("["+openOf("B1", critical, rawSecurity)+"]", kindNotReady),
			"```"+review.FindingsFence, "```other", 1)
		got, rr, err := runReview(t, request(), first, withBlockers("[]", kindReady))
		if !errors.Is(err, review.ErrUnreadable) || got.Verdict == review.Ready {
			t.Errorf("Review = %+v, %v; want ErrUnreadable", got, err)
		}
		if _, note, _ := strings.Cut(string(rr.Calls()[5].Stdin), review.CorrectionNote); !strings.Contains(note, "B1") {
			t.Errorf("correction note does not name B1: %q", note)
		}
	})
	t.Run("OC-73_the_note_names_every_open_blocker_of_the_first_answer", func(t *testing.T) {
		_, rr, err := runReview(t, request(),
			withBlockers("["+openOf("B1", critical, rawSecurity)+","+noKind+"]", kindNotReady),
			withBlockers("["+openOf("B1", critical, rawSecurity)+","+openOf("B7", mustFix, rawWrong)+"]", kindNotReady))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		_, note, _ := strings.Cut(string(rr.Calls()[5].Stdin), review.CorrectionNote)
		for _, want := range []string{"B1", "B7", `"status": "minor"`} {
			if !strings.Contains(note, want) {
				t.Errorf("correction note lacks %q: %q", want, note)
			}
		}
	})
	t.Run("OC-73_an_explicit_downgrade_makes_a_blocker_without_a_kind_minor", func(t *testing.T) {
		logs := captureLog(t)
		got, _, err := runReview(t, request(), withBlockers("["+noKind+"]", kindNotReady),
			withBlockers("["+minorOf("B7", mustFix, "")+"]", kindReady))
		if err != nil || got.Verdict != review.Ready || len(got.Blockers) != 0 {
			t.Errorf("Review = %+v, %v; want ready, the minor finding out of the blockers", got, err)
		}
		if !strings.Contains(logs.String(), "B7") {
			t.Errorf("log %q does not name the downgraded B7", logs.String())
		}
	})
	t.Run("OC-73_a_first_answer_cannot_use_the_minor_status", func(t *testing.T) {
		minor := withBlockers("["+minorOf("B7", mustFix, "")+"]", kindReady)
		got, _, err := runReview(t, request(), minor, minor)
		if !errors.Is(err, review.ErrUnreadable) || got.Verdict == review.Ready {
			t.Errorf("Review = %+v, %v; want ErrUnreadable", got, err)
		}
	})
}
