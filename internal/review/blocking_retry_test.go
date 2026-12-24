package review_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/ledger"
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

// withField returns the blocker JSON b with the raw JSON field added.
func withField(b, field string) string { return strings.Replace(b, "{", "{"+field+",", 1) }

// renamed returns the blocker JSON b under another id with its content kept.
func renamed(b, from, to string) string {
	return strings.Replace(b, `{"id":"`+from+`"`, `{"id":"`+to+`"`, 1)
}

// TestCorrectionRetryFirstAnswerRulesOC73 covers SCENARIOS OC-73: the first answer stays the authority; the
// correction retry only supplies a missing kind or downgrades a blocker without one.
func TestCorrectionRetryFirstAnswerRulesOC73(t *testing.T) {
	const (
		mustFix  = model.BlockerMustFix
		critical = model.BlockerCritical
	)
	noKind, real := openOf("B7", mustFix, ""), openOf("B1", mustFix, rawWrong)
	for name, tt := range map[string]struct{ first, second, verdict string }{
		"a_minor_that_swaps_content_with_a_blocker_of_a_kind": {real + "," + noKind,
			renamed(openOf("B7", mustFix, rawWrong), "B7", "B1") + "," + renamed(minorOf("B1", mustFix, ""), "B1", "B7"),
			kindNotReady},
		"a_minor_that_swaps_content_with_another_one_without_a_kind": {noKind + "," + openOf("B8", mustFix, ""),
			renamed(minorOf("B8", mustFix, ""), "B8", "B7") + "," + renamed(openOf("B7", mustFix, rawWrong), "B7", "B8"),
			kindNotReady},
		"a_minor_with_new_content": {noKind, strings.Replace(strings.Replace(minorOf("B7", mustFix, ""),
			"finding B7", "a typo", 1), "x.go:3", "y.go:9", 1), kindReady},
		"a_renamed_blocker": {noKind, renamed(openOf("B7", mustFix, rawWrong), "B7", "B9"), kindNotReady},
		"two_blockers_merged_into_one": {real + "," + noKind,
			strings.Replace(real, "finding B1", "finding B1 and finding B7", 1), kindNotReady},
		"a_blocker_of_a_kind_turned_done": {real + "," + noKind,
			strings.Replace(real, `"open"`, `"done"`, 1) + "," + minorOf("B7", mustFix, ""), kindReady},
		"a_blocker_of_a_kind_turned_follow_up": {real + "," + noKind,
			openOf("B1", model.BlockerFollowUp, rawWrong) + "," + minorOf("B7", mustFix, ""), kindReady},
		"a_ready_verdict_with_a_blocker_left": {real + "," + noKind, real + "," + minorOf("B7", mustFix, ""), kindReady},
		"a_ready_verdict_next_to_a_new_blocker": {noKind,
			minorOf("B7", mustFix, "") + "," + openOf("B9", critical, rawSecurity), kindReady},
		"a_security_hint_answered_with_another_kind": {openOf("B7", mustFix, `"security-hole"`),
			openOf("B7", mustFix, `"wrong-user-docs"`), kindNotReady},
		"a_critical_first_called_minor_and_then_left_out": {minorOf("B1", critical, ""), "", kindReady},
	} {
		t.Run("OC-73_"+name+"_is_unreadable", func(t *testing.T) {
			got, _, err := runReview(t, request(), withBlockers("["+tt.first+"]", kindNotReady),
				withBlockers("["+tt.second+"]", tt.verdict))
			if !errors.Is(err, review.ErrUnreadable) || got.Verdict == review.Ready {
				t.Errorf("Review = %+v, %v; want ErrUnreadable, never ready", got, err)
			}
		})
	}
	t.Run("OC-73_every_field_but_the_missing_kind_stays_from_the_first_answer", func(t *testing.T) {
		late := withField(openOf("B1", mustFix, rawWrong), `"in_fix_diff":true`)
		quoted := withField(noKind, `"rule_quote":"never do this"`)
		followUp := openOf("B3", model.BlockerFollowUp, rawSecurity)
		reworded := strings.NewReplacer("finding B1", "nothing much", "x.go:3", "z.go:1", `"a"`, `"b"`).
			Replace(openOf("B1", mustFix, `"wrong-user-docs"`))
		logs := captureLog(t)
		got, _, err := runReview(t, request(),
			withBlockers("["+late+","+quoted+","+followUp+"]", kindNotReady),
			withBlockers("["+reworded+","+openOf("B7", mustFix, rawWrong)+","+openOf("B9", mustFix, rawWrong)+"]", kindNotReady))
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		want := []model.Blocker{
			{ID: "B1", Class: mustFix, Impact: model.ImpactWrongBehaviour, Summary: "finding B1", InFixDiff: true},
			{ID: "B7", Class: mustFix, Impact: model.ImpactWrongBehaviour, Summary: "finding B7", RuleQuote: "never do this"},
			{ID: "B3", Class: model.BlockerFollowUp, Impact: model.ImpactSecurity, Summary: "finding B3"},
		}
		for i := range want {
			want[i].Evidence, want[i].Acceptance, want[i].Status = wantMustFix.Evidence, "a", model.BlockerOpen
		}
		if diff := cmp.Diff(want, got.Blockers); diff != "" {
			t.Errorf("blockers (-want +got):\n%s", diff)
		}
		if !strings.Contains(logs.String(), "B9") {
			t.Errorf("log %q does not name the new B9 that is not taken over", logs.String())
		}
	})
	t.Run("OC-73_a_late_blocker_stays_blocking_in_the_ledger_when_the_retry_forgets_its_fields", func(t *testing.T) {
		got, _, err := runReview(t, request(),
			withBlockers("["+withField(noKind, `"in_fix_diff":true`)+"]", kindNotReady),
			withBlockers("["+openOf("B7", mustFix, rawWrong)+"]", kindNotReady))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if out := ledger.Apply(nil, model.BlockerProgress{Rounds: 1}, got.Blockers); len(out.Demoted) != 0 {
			t.Errorf("Demoted = %v, want none", out.Demoted)
		}
	})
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
	t.Run("OC-73_a_downgrade_with_a_new_summary_keeps_the_path", func(t *testing.T) {
		got, _, err := runReview(t, request(), withBlockers("["+noKind+"]", kindNotReady),
			withBlockers("["+strings.Replace(minorOf("B7", mustFix, ""), "finding B7", "a typo", 1)+"]", kindReady))
		if err != nil || got.Verdict != review.Ready {
			t.Errorf("Review = %+v, %v; want ready", got, err)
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
