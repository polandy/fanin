package review_test

import (
	"bytes"
	"log/slog"
	"slices"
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

// withStatus returns the blocker JSON b with another status.
func withStatus(b, status string) string {
	return strings.Replace(b, `"status":"open"`, `"status":"`+status+`"`, 1)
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

// The statuses a correction retry may try to close a blocker with; minor is none of the known ones.
const (
	statusMinor = "minor"
	statusDone  = string(model.BlockerDone)
)

// TestCorrectionRetryOnlyAddsOC73 covers SCENARIOS OC-73: the correction retry supplies a missing kind and adds
// blockers; it never closes, lowers or changes one of the first answer.
func TestCorrectionRetryOnlyAddsOC73(t *testing.T) {
	const (
		mustFix  = model.BlockerMustFix
		critical = model.BlockerCritical
	)
	noKind, real := openOf("B7", mustFix, ""), openOf("B1", mustFix, rawWrong)
	kind := openOf("B7", mustFix, rawWrong)
	for name, tt := range map[string]struct{ first, second, verdict string }{
		"a_minor_that_names_a_kind":              {noKind, withStatus(kind, statusMinor), kindReady},
		"a_minor_without_a_kind":                 {noKind, withStatus(noKind, statusMinor), kindReady},
		"a_minor_for_the_misspelled_data_loss":   {openOf("B7", mustFix, `"data_loss"`), withStatus(noKind, statusMinor), kindReady},
		"a_minor_for_the_misspelled_behaviour":   {openOf("B7", mustFix, `"wrong-behavior"`), withStatus(noKind, statusMinor), kindReady},
		"a_misspelled_kind_that_stays":           {openOf("B7", mustFix, `"data_loss"`), noKind, kindNotReady},
		"a_renamed_blocker":                      {noKind, renamed(kind, "B7", "B9"), kindNotReady},
		"two_blockers_merged_into_one":           {real + "," + noKind, strings.Replace(real, "finding B1", "B1 and B7", 1), kindNotReady},
		"a_new_blocker_without_a_kind":           {noKind, kind + "," + openOf("B9", mustFix, ""), kindNotReady},
		"a_ready_verdict_next_to_a_new_blocker":  {noKind, kind + "," + openOf("B9", critical, rawSecurity), kindReady},
		"a_ready_verdict_with_the_kind_supplied": {noKind, kind, kindReady},
		"a_first_answer_with_an_unknown_status":  {withStatus(openOf("B1", critical, ""), statusMinor), "", kindReady},
	} {
		t.Run("OC-73_"+name+"_is_not_ready", func(t *testing.T) {
			got, _, err := runReview(t, request(), withBlockers("["+tt.first+"]", kindNotReady),
				withBlockers("["+tt.second+"]", tt.verdict))
			if err != nil || got.Verdict != review.NotReady || !slices.ContainsFunc(got.Blockers, model.Blocker.Open) {
				t.Errorf("Review = %+v, %v; want not ready with an open blocker", got, err)
			}
		})
	}
	for _, tt := range []struct{ name, first, second, lost string }{
		{"an_omitted_must_fix_without_a_kind", noKind, "", "B7"},
		{"an_omitted_critical_without_a_kind", openOf("B1", critical, ""), "", "B1"},
		{"an_omitted_security_blocker", openOf("B1", critical, rawSecurity) + "," + noKind, kind, "B1"},
		{"an_omitted_owner_decision", openOf("B1", model.BlockerOwnerDecision, "") + "," + noKind, kind, "B1"},
		{"a_blocker_turned_done", real + "," + noKind, withStatus(real, statusDone) + "," + withStatus(kind, statusDone), "B1"},
		{"a_blocker_turned_follow_up", noKind, openOf("B7", model.BlockerFollowUp, rawWrong), "B7"},
	} {
		t.Run("OC-73_a_ready_retry_with_"+tt.name+"_is_not_ready_and_logged", func(t *testing.T) {
			logs := captureLog(t)
			got, _, err := runReview(t, request(), withBlockers("["+tt.first+"]", kindNotReady),
				withBlockers("["+tt.second+"]", kindReady))
			if err != nil || got.Verdict != review.NotReady {
				t.Fatalf("Review = %+v, %v; want not ready", got, err)
			}
			if !slices.ContainsFunc(got.Blockers, func(b model.Blocker) bool { return b.ID == tt.lost && b.Open() }) ||
				!strings.Contains(logs.String(), tt.lost) {
				t.Errorf("blockers %+v and log %q; want %s open in both", got.Blockers, logs.String(), tt.lost)
			}
		})
	}
	t.Run("OC-73_every_field_but_the_missing_kind_stays_and_a_new_blocker_joins", func(t *testing.T) {
		late := withField(openOf("B1", critical, rawWrong), `"in_fix_diff":true`)
		quoted := withField(noKind, `"rule_quote":"never do this"`)
		followUp := openOf("B3", model.BlockerFollowUp, rawSecurity)
		reworded := strings.NewReplacer("finding B1", "nothing much", "x.go:3", "z.go:1", `"a"`, `"b"`).
			Replace(openOf("B1", mustFix, `"wrong-user-docs"`))
		got, _, err := runReview(t, request(),
			withBlockers("["+late+","+quoted+","+followUp+"]", kindNotReady),
			withBlockers("["+reworded+","+kind+","+openOf("B9", mustFix, rawSecurity)+"]", kindNotReady))
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		want := []model.Blocker{
			{ID: "B1", Class: critical, Impact: model.ImpactWrongBehaviour, Summary: "finding B1", InFixDiff: true},
			{ID: "B7", Class: mustFix, Impact: model.ImpactWrongBehaviour, Summary: "finding B7", RuleQuote: "never do this"},
			{ID: "B3", Class: model.BlockerFollowUp, Impact: model.ImpactSecurity, Summary: "finding B3"},
			{ID: "B9", Class: mustFix, Impact: model.ImpactSecurity, Summary: "finding B9"},
		}
		for i := range want {
			want[i].Evidence, want[i].Acceptance, want[i].Status = wantMustFix.Evidence, "a", model.BlockerOpen
		}
		if diff := cmp.Diff(want, got.Blockers); diff != "" {
			t.Errorf("blockers (-want +got):\n%s", diff)
		}
	})
	t.Run("OC-73_a_late_blocker_stays_blocking_in_the_ledger_when_the_retry_forgets_its_fields", func(t *testing.T) {
		got, _, err := runReview(t, request(),
			withBlockers("["+withField(noKind, `"in_fix_diff":true`)+"]", kindNotReady),
			withBlockers("["+kind+"]", kindNotReady))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if out := ledger.Apply(nil, model.BlockerProgress{Rounds: 1}, got.Blockers); len(out.Demoted) != 0 {
			t.Errorf("Demoted = %v, want none", out.Demoted)
		}
	})
	t.Run("OC-73_a_ledger_blocker_open_in_either_answer_is_open", func(t *testing.T) {
		req := request()
		req.Ledger, req.Since = []model.Blocker{wantMustFix}, parentSHA
		for name, tt := range map[string]struct{ first, second string }{
			"done_then_open":           {doneJSON, mustFixJSON},
			"open_then_done":           {mustFixJSON, doneJSON},
			"done_then_open_follow_up": {doneJSON, openOf("B1", model.BlockerFollowUp, rawWrong)},
		} {
			got, _, err := runReview(t, req, withBlockers("["+tt.first+","+noKind+"]", kindNotReady),
				withBlockers("["+tt.second+","+kind+"]", kindNotReady))
			if err != nil || len(got.Blockers) != 2 {
				t.Errorf("%s: Review = %+v, %v; want B1 and B7", name, got, err)
				continue
			}
			if b := ledger.Apply(req.Ledger, model.BlockerProgress{Rounds: 1}, got.Blockers).Ledger[0]; !b.Open() {
				t.Errorf("%s: ledger blocker = %+v, want open", name, b)
			}
		}
	})
	t.Run("OC-73_a_ready_retry_without_a_blocker_block_is_not_ready", func(t *testing.T) {
		got, _, err := runReview(t, request(), withBlockers("["+noKind+"]", kindNotReady), readyBody)
		if err != nil || got.Verdict != review.NotReady || len(got.Blockers) != 1 || !got.Blockers[0].Open() {
			t.Errorf("Review = %+v, %v; want not ready with the first answer's blocker", got, err)
		}
	})
	t.Run("OC-73_a_retry_for_another_reason_keeps_the_blockers_too", func(t *testing.T) {
		first := strings.Replace(withBlockers("["+openOf("B1", critical, rawSecurity)+"]", kindNotReady),
			"```"+review.FindingsFence, "```other", 1)
		got, _, err := runReview(t, request(), first, withBlockers("[]", kindReady))
		if err != nil || got.Verdict != review.NotReady || len(got.Blockers) != 1 || !got.Blockers[0].Open() {
			t.Errorf("Review = %+v, %v; want not ready with the first answer's blocker", got, err)
		}
	})
	t.Run("OC-73_the_note_names_every_open_blocker_and_says_the_retry_only_adds", func(t *testing.T) {
		_, rr, err := runReview(t, request(),
			withBlockers("["+openOf("B1", critical, rawSecurity)+","+noKind+"]", kindNotReady),
			withBlockers("["+openOf("B1", critical, rawSecurity)+","+kind+"]", kindNotReady))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		_, note, _ := strings.Cut(string(rr.Calls()[5].Stdin), review.CorrectionNote)
		for _, want := range []string{"B1", "B7", "can only add", "next full review"} {
			if !strings.Contains(note, want) {
				t.Errorf("correction note lacks %q: %q", want, note)
			}
		}
		if strings.Contains(note, `"status": "minor"`) {
			t.Errorf("correction note offers a downgrade: %q", note)
		}
	})
}

// retryEntries are the answers a retry may give for the blocker of id: left out, or every status, class and kind.
func retryEntries(id string) []string {
	entries := []string{""}
	for _, status := range []string{"open", statusDone, statusMinor} {
		for _, class := range []model.BlockerClass{model.BlockerMustFix, model.BlockerFollowUp} {
			for _, impact := range []string{"", `"data_loss"`, rawWrong} {
				entries = append(entries, withStatus(openOf(id, class, impact), status))
			}
		}
	}
	return entries
}

// TestCorrectionRetryNeverLoosensOC73 covers SCENARIOS OC-73: for two held blockers and every status, class, kind,
// omission and swap of the retry, the review is not ready and its open blockers contain those of the first answer.
func TestCorrectionRetryNeverLoosensOC73(t *testing.T) {
	captureLog(t)
	readable := 0
	for _, first := range [][2]string{
		{openOf("B1", model.BlockerMustFix, ""), openOf("B2", model.BlockerMustFix, rawWrong)},
		{openOf("B1", model.BlockerCritical, `"data_loss"`), openOf("B2", model.BlockerMustFix, "")},
	} {
		body := withBlockers("["+first[0]+","+first[1]+"]", kindNotReady)
		held, err := review.ParseBlockers(body, true)
		if err != nil {
			t.Fatalf("ParseBlockers: %v", err)
		}
		for _, a := range retryEntries("B1") {
			for _, b := range retryEntries("B2") {
				both := strings.Trim(a+","+b, ",")
				swapped := strings.NewReplacer("finding B1", "finding B2", "finding B2", "finding B1").Replace(both)
				for _, second := range []string{both, swapped} {
					for _, verdict := range []string{kindReady, kindNotReady} {
						got, _, err := runReview(t, request(), body, withBlockers("["+second+"]", verdict))
						if err != nil {
							t.Fatalf("Review: %v", err)
						}
						posted := strings.HasPrefix(got.Text, "## PR quality review: not ready") // by fanind, for an unreadable retry
						if !posted {
							readable++
						}
						if lost := lostOf(held, got.Blockers, !posted); got.Verdict != review.NotReady || len(lost) > 0 {
							t.Errorf("first %s, retry %s %s: %s without %v", first, verdict, second, got.Verdict, lost)
						}
					}
				}
			}
		}
	}
	if readable == 0 {
		t.Error("no retry was readable; the property was never checked")
	}
}

// lostOf returns the IDs of the held blockers that got does not carry with their text, no field weaker and, when kind is set,
// a kind.
func lostOf(held, got []model.Blocker, kind bool) []string {
	var lost []string
	for _, h := range held {
		if !slices.ContainsFunc(got, func(b model.Blocker) bool {
			return (b.Impact.Blocks() || !kind) && len(weakerFields(b, h)) == 0 && b.Summary == h.Summary &&
				b.Evidence == h.Evidence && b.Acceptance == h.Acceptance
		}) {
			lost = append(lost, h.ID)
		}
	}
	return lost
}
