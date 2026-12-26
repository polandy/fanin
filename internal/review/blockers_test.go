package review_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

func blockerBlock(json string) string { return "```" + review.BlockersFence + "\n" + json + "\n```" }

// withBlockers is a review comment with an empty findings block and the given blocker block and verdict.
func withBlockers(blockers, verdict string) string {
	return "## PR quality review\n\n- x.go:3 lacks a test.\n\n```" + review.FindingsFence + "\n[]\n```\n\n" +
		blockerBlock(blockers) + "\n\nMerge readiness: " + verdict
}

// noIDsBody is a Not-ready review without a blockers block.
const noIDsBody = "## PR quality review\n\n- x.go:3 lacks a test.\n\n```fanin-findings\n[]\n```\n\nMerge readiness: Not ready"

const (
	mustFixJSON = `{"id":"B1","class":"must-fix","impact":"untested-behaviour","summary":"no test","evidence":"internal/x.go:3",` +
		`"acceptance":"a test cites the scenario","status":"open"}`
	doneJSON = `{"id":"B1","class":"must-fix","impact":"untested-behaviour","summary":"no test","evidence":"internal/x.go:3",` +
		`"acceptance":"a test cites the scenario","status":"done"}`
	followUpJSON = `{"id":"B2","class":"follow-up","summary":"rename","evidence":"CLAUDE.md: names",` +
		`"acceptance":"renamed","status":"open"}`
)

var wantMustFix = model.Blocker{ID: "B1", Class: model.BlockerMustFix,
	Impact: model.ImpactUntestedBehaviour, Summary: "no test", Evidence: "internal/x.go:3",
	Acceptance: "a test cites the scenario", Status: model.BlockerOpen}

// see SCENARIOS OC-23
func TestParseBlockers(t *testing.T) {
	t.Run("OC-23_a_list_is_parsed_in_order", func(t *testing.T) {
		got, err := review.ParseBlockers(withBlockers("["+mustFixJSON+","+followUpJSON+"]", "Not ready"), true)
		if err != nil {
			t.Fatalf("ParseBlockers: %v", err)
		}
		if len(got) != 2 || got[0] != wantMustFix || got[1].ID != "B2" || got[1].Class != model.BlockerFollowUp {
			t.Errorf("blockers = %+v, want B1 must-fix then B2 follow-up", got)
		}
	})
	t.Run("OC-30_a_description_blocker_is_parsed_and_blocks", func(t *testing.T) {
		j := `[{"id":"D1","class":"description","summary":"body lacks the issue","evidence":"PR body",` +
			`"acceptance":"body names the issue","status":"open"}]`
		got, err := review.ParseBlockers(withBlockers(j, "Not ready"), true)
		if err != nil || got[0].Class != model.BlockerDescription || !got[0].Class.Blocking() {
			t.Errorf("ParseBlockers = %+v, %v; want a blocking description blocker", got, err)
		}
	})
	t.Run("OC-23_the_late_finding_fields_are_read", func(t *testing.T) {
		j := `[{"id":"B3","class":"must-fix","summary":"s","evidence":"e","acceptance":"a","status":"open",` +
			`"in_fix_diff":true,"rule_quote":"No magic strings."}]`
		got, err := review.ParseBlockers(withBlockers(j, "Not ready"), true)
		if err != nil || !got[0].InFixDiff || got[0].RuleQuote != "No magic strings." {
			t.Errorf("ParseBlockers = %+v, %v; want in_fix_diff and the rule quote", got, err)
		}
	})
	t.Run("OC-23_the_impact_is_read_and_a_wrong_or_missing_one_is_no_error", func(t *testing.T) {
		for raw, want := range map[string]model.BlockerImpact{`"wrong-behaviour"`: model.ImpactWrongBehaviour,
			`"data-loss"`: model.ImpactDataLoss, `"security"`: model.ImpactSecurity, `"nit"`: "", `null`: "", `7`: "", ``: ""} {
			b := followUpJSON
			if raw != "" {
				b = strings.TrimSuffix(b, "}") + `,"impact":` + raw + "}"
			}
			got, err := review.ParseBlockers(withBlockers("["+b+"]", "Ready"), true)
			if err != nil || len(got) != 1 {
				t.Errorf("impact %s: ParseBlockers = %+v, %v; want the follow-up", raw, got, err)
				continue
			}
			if got[0].Impact.Valid() != (want != "") || want != "" && got[0].Impact != want {
				t.Errorf("impact %s: got %q, want %q", raw, got[0].Impact, want)
			}
		}
	})
	t.Run("OC-23_a_missing_block_is_no_blockers_unless_required", func(t *testing.T) {
		got, err := review.ParseBlockers(readyBody, false)
		if err != nil || got != nil {
			t.Errorf("ParseBlockers = %v, %v; want nil, nil", got, err)
		}
	})
	t.Run("OC-23_an_empty_list_is_no_blockers", func(t *testing.T) {
		got, err := review.ParseBlockers(withBlockers("[]", "Ready"), true)
		if err != nil || len(got) != 0 {
			t.Errorf("ParseBlockers = %v, %v; want none", got, err)
		}
	})
}

// see SCENARIOS OC-23
func TestParseBlockersUnreadable(t *testing.T) {
	tests := map[string]string{
		"OC-23_missing_block": readyBody,
		"OC-23_no_id": withBlockers(`[{"class":"must-fix","summary":"s","evidence":"e","acceptance":"a",`+
			`"status":"open"}]`, "Not ready"),
		"OC-23_id_with_a_space": withBlockers(`[{"id":"B 1","class":"must-fix","summary":"s","evidence":"e",`+
			`"acceptance":"a","status":"open"}]`, "Not ready"),
		"OC-23_duplicate_id": withBlockers("["+mustFixJSON+","+mustFixJSON+"]", "Not ready"),
		"OC-23_unknown_class": withBlockers(`[{"id":"B1","class":"nit","summary":"s","evidence":"e",`+
			`"acceptance":"a","status":"open"}]`, "Not ready"),
		"OC-23_unknown_status": withBlockers(`[{"id":"B1","class":"must-fix","summary":"s","evidence":"e",`+
			`"acceptance":"a","status":"maybe"}]`, "Not ready"),
		"OC-23_no_evidence": withBlockers(`[{"id":"B1","class":"must-fix","summary":"s","evidence":" ",`+
			`"acceptance":"a","status":"open"}]`, "Not ready"),
		"OC-23_no_acceptance": withBlockers(`[{"id":"B1","class":"must-fix","summary":"s","evidence":"e",`+
			`"acceptance":"","status":"open"}]`, "Not ready"),
		"OC-23_unknown_key": withBlockers(`[{"id":"B1","class":"must-fix","summary":"s","evidence":"e",`+
			`"acceptance":"a","status":"open","why":"x"}]`, "Not ready"),
		"OC-23_not_json":   withBlockers(`not json`, "Not ready"),
		"OC-23_two_blocks": withBlockers("["+mustFixJSON+"]", "Not ready") + "\n" + blockerBlock("[]"),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := review.ParseBlockers(body, true); !errors.Is(err, review.ErrUnreadable) {
				t.Errorf("ParseBlockers err = %v, want ErrUnreadable", err)
			}
		})
	}
}

func runReview(t *testing.T, req review.Request, bodies ...string) (review.Result, *testutil.RecordingRunner, error) {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	replies := make([]testutil.Reply, len(bodies))
	for i := range replies {
		replies[i] = testutil.Reply{Stdout: okJSON}
	}
	scriptOK(rr, replies...)
	cs := [][]forge.Comment{{}}
	for _, b := range bodies {
		cs = append(cs, []forge.Comment{comment(9, b)})
	}
	got, err := newSetup(rr, newForge(cs...)).reviewer().Review(context.Background(), req)
	return got, rr, err
}

// ownIDs returns the blockers of res with the IDs and summaries the reviewer gave them, also after a held review.
func ownIDs(res review.Result) []model.Blocker {
	out := slices.Clone(res.Blockers)
	for i, b := range out {
		if id, summary, ok := strings.Cut(b.Summary, review.HeldNote); ok {
			out[i].ID, out[i].Summary = id, summary
		}
	}
	return out
}

// onlyFanindBlocker reports whether res has the one blocker fanind raises for a held not ready without a readable one.
func onlyFanindBlocker(res review.Result) bool {
	return len(res.Blockers) == 1 && res.Held && strings.HasPrefix(res.Blockers[0].ID, review.HeldPrefix) && res.Blockers[0].Open()
}

// see SCENARIOS OC-23
func TestReviewBlockers(t *testing.T) {
	t.Run("OC-23_the_prompt_asks_for_ids_classes_evidence_and_acceptance", func(t *testing.T) {
		_, rr, err := runReview(t, request(), withBlockers("["+mustFixJSON+"]", "Not ready"))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		prompt := string(rr.Calls()[4].Stdin)
		for _, want := range []string{review.BlockersFence, "must-fix", "follow-up", "owner-decision", "critical",
			"evidence", "acceptance"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt lacks %q: %q", want, prompt)
			}
		}
	})
	t.Run("OC-23_the_result_carries_the_blockers", func(t *testing.T) {
		got, _, err := runReview(t, request(), withBlockers("["+mustFixJSON+"]", "Not ready"))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if diff := cmp.Diff([]model.Blocker{wantMustFix}, got.Blockers); diff != "" {
			t.Errorf("blockers (-want +got):\n%s", diff)
		}
	})
	t.Run("OC-23_a_not_ready_review_without_ids_is_retried_once_with_a_correction_note", func(t *testing.T) {
		got, rr, err := runReview(t, request(), noIDsBody, withBlockers("["+mustFixJSON+"]", "Not ready"))
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready on the retry", got, err)
		}
		second := string(rr.Calls()[5].Stdin)
		if !strings.Contains(second, review.CorrectionNote) || !strings.Contains(second, review.BlockersFence) {
			t.Errorf("retry prompt does not name the blocker block: %q", second)
		}
	})
	t.Run("OC-23_a_second_review_without_ids_is_not_ready_with_a_blocker_of_fanind", func(t *testing.T) {
		got, _, err := runReview(t, request(), noIDsBody, noIDsBody)
		if err != nil || got.Verdict != review.NotReady || !onlyFanindBlocker(got) {
			t.Errorf("Review = %+v, %v; want not ready with %s", got, err, review.HeldPrefix)
		}
	})
	t.Run("OC-23_a_not_ready_review_without_an_open_blocking_blocker_gets_one_of_fanind", func(t *testing.T) {
		got, _, err := runReview(t, request(), withBlockers("["+followUpJSON+"]", "Not ready"),
			withBlockers("["+doneJSON+"]", "Not ready"))
		if err != nil || got.Verdict != review.NotReady || !onlyFanindBlocker(got) {
			t.Errorf("Review = %+v, %v; want not ready with %s", got, err, review.HeldPrefix)
		}
	})
	t.Run("OC-23_a_ready_review_with_an_open_must_fix_blocker_is_not_ready", func(t *testing.T) {
		got, _, err := runReview(t, request(), withBlockers("["+mustFixJSON+"]", "Ready"),
			withBlockers("["+mustFixJSON+"]", "Ready"))
		if err != nil || got.Verdict != review.NotReady || len(got.Blockers) != 1 || ownIDs(got)[0].ID != "B1" {
			t.Errorf("Review = %+v, %v; want not ready with B1", got, err)
		}
	})
	t.Run("OC-23_a_ready_review_may_carry_a_follow_up", func(t *testing.T) {
		got, _, err := runReview(t, request(), withBlockers("["+followUpJSON+"]", "Ready"))
		if err != nil || got.Verdict != review.Ready || len(got.Blockers) != 1 {
			t.Errorf("Review = %+v, %v; want ready with the follow-up", got, err)
		}
	})
}

// see SCENARIOS OC-24
func TestReviewDelta(t *testing.T) {
	ledger := []model.Blocker{wantMustFix}
	req := func() review.Request {
		r := request()
		r.Ledger = ledger
		r.Since = parentSHA
		r.Claim = &model.Result{Kind: model.ResultDonePR, PR: number, Text: "B1: done in 0abc"}
		return r
	}
	t.Run("OC-24_the_prompt_carries_the_ledger_the_answers_and_the_diff_since_the_last_review", func(t *testing.T) {
		_, rr, err := runReview(t, req(), withBlockers("["+doneJSON+"]", "Ready"))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		prompt := string(rr.Calls()[4].Stdin)
		for _, want := range []string{"Delta review", `"id":"B1"`, "internal/x.go:3", "a test cites the scenario",
			"B1: done in 0abc", "git diff " + parentSHA + ".." + headSHA, "done or open"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt lacks %q: %q", want, prompt)
			}
		}
	})
	t.Run("OC-24_the_reviewer_sets_each_blocker_done_or_open", func(t *testing.T) {
		got, _, err := runReview(t, req(), withBlockers("["+doneJSON+"]", "Ready"))
		if err != nil || got.Verdict != review.Ready || got.Blockers[0].Status != model.BlockerDone {
			t.Errorf("Review = %+v, %v; want ready with B1 done", got, err)
		}
	})
	t.Run("OC-24_a_review_that_leaves_a_ledger_blocker_out_is_retried", func(t *testing.T) {
		got, rr, err := runReview(t, req(), withBlockers("[]", "Ready"), withBlockers("["+doneJSON+"]", "Ready"))
		if err != nil || got.Blockers[0].ID != "B1" {
			t.Fatalf("Review = %+v, %v; want B1 on the retry", got, err)
		}
		if second := string(rr.Calls()[5].Stdin); !strings.Contains(second, "B1") {
			t.Errorf("retry prompt does not name the missing blocker: %q", second)
		}
	})
	t.Run("OC-24_a_delta_review_without_a_block_is_unreadable", func(t *testing.T) {
		_, _, err := runReview(t, req(), readyBody, readyBody)
		if !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("OC-50_a_blocker_the_owner_accepted_is_left_out_of_the_ledger_the_reviewer_sees", func(t *testing.T) {
		r := req()
		accepted := wantMustFix
		accepted.ID, accepted.Status = "B9", model.BlockerAccepted
		r.Ledger = []model.Blocker{wantMustFix, accepted}
		_, rr, err := runReview(t, r, withBlockers("["+doneJSON+"]", "Ready"))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if prompt := string(rr.Calls()[4].Stdin); !strings.Contains(prompt, `"id":"B1"`) ||
			strings.Contains(prompt, `"id":"B9"`) {
			t.Errorf("prompt = %q, want B1 and not the accepted B9", prompt)
		}
	})
	t.Run("OC-24_without_a_ledger_there_is_no_delta_note", func(t *testing.T) {
		_, rr, err := runReview(t, request(), withBlockers("["+mustFixJSON+"]", "Not ready"))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if prompt := string(rr.Calls()[4].Stdin); strings.Contains(prompt, "Delta review") {
			t.Errorf("round one prompt has a delta note: %q", prompt)
		}
	})
}
