package review_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// strangeID is an ID with fanind's prefix that fanind never raised for the PR of request().
const strangeID = ledger.OwnPrefix + "feature-map-0123456789ab"

// asID is blocker JSON j under ID id instead of B1.
func asID(j, id string) string { return strings.Replace(j, `"B1"`, `"`+id+`"`, 1) }

// list is a blockers block of the entries.
func list(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }

// statusOf is the status of blocker id in blockers, empty when it is missing.
func statusOf(blockers []model.Blocker, id string) model.BlockerStatus {
	if i := slices.IndexFunc(blockers, func(b model.Blocker) bool { return b.ID == id }); i >= 0 {
		return blockers[i].Status
	}
	return ""
}

// openAtLeast reports whether ledger holds an open blocker of class or a stronger one, so that nothing merges unasked.
func openAtLeast(ledger []model.Blocker, class model.BlockerClass) bool {
	order := []model.BlockerClass{model.BlockerFollowUp, model.BlockerOwnerDecision, model.BlockerDescription,
		model.BlockerMustFix, model.BlockerCritical}
	return slices.ContainsFunc(ledger, func(b model.Blocker) bool {
		return b.Open() && slices.Index(order, b.Class) >= slices.Index(order, class)
	})
}

// wantHeld fails unless the review ended through the path for unreadable reviews: held not ready (OC-85), never
// ready, with the open blockers in open and no entry of strangeID.
func wantHeld(t *testing.T, got review.Result, err error, open ...string) {
	t.Helper()
	if err != nil || got.Verdict != review.NotReady || !got.Held {
		t.Fatalf("Review = %+v, %v; want held not ready and no pass", got, err)
	}
	for _, id := range open {
		if s := statusOf(got.Blockers, id); s != model.BlockerOpen {
			t.Errorf("%s = %q, want open: %+v", id, s, got.Blockers)
		}
	}
	if s := statusOf(got.Blockers, strangeID); s != "" {
		t.Errorf("%s = %q, want no entry of an ID fanind never raised", strangeID, s)
	}
}

// see SCENARIOS VF-67
func TestUnknownOwnIDVF67(t *testing.T) {
	strange := withBlockers(list(mustFixJSON, asID(mustFixJSON, "B2"), asID(mustFixJSON, strangeID)), "Not ready")
	earlier := func() review.Request {
		req := request()
		req.Ledger = []model.Blocker{wantMustFix}
		return req
	}
	t.Run("VF-67_an_unknown_fanind_id_beside_a_real_must-fix_makes_the_review_unreadable", func(t *testing.T) {
		got, rr, err := runReview(t, earlier(), strange, strange)
		wantHeld(t, got, err, "B1")
		retry := string(rr.Calls()[5].Stdin)
		if !strings.Contains(retry, review.CorrectionNote) || !strings.Contains(retry, strangeID) {
			t.Errorf("retry prompt does not name %s: %q", strangeID, retry)
		}
	})
	t.Run("VF-67_a_retry_that_omits_or_closes_blockers_of_the_unreadable_answer_closes_nothing", func(t *testing.T) {
		retry := withBlockers(list(doneJSON, asID(mustFixJSON, "B3")), "Not ready")
		got, _, err := runReview(t, earlier(), strange, retry)
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		for _, id := range []string{"B1", "B2", "B3"} {
			if s := statusOf(got.Blockers, id); s != model.BlockerOpen {
				t.Errorf("%s = %q, want open: %+v", id, s, got.Blockers)
			}
		}
		if s := statusOf(got.Blockers, strangeID); s != "" {
			t.Errorf("%s = %q, want no entry of an ID fanind never raised", strangeID, s)
		}
	})
	t.Run("VF-67_the_retry_of_an_answer_that_blocked_under_an_unknown_fanind_id_cannot_be_ready", func(t *testing.T) {
		alone := withBlockers(list(asID(mustFixJSON, strangeID)), "Not ready")
		got, _, err := runReview(t, request(), alone, withBlockers("[]", "Ready"))
		wantHeld(t, got, err)
	})
	t.Run("VF-67_an_unknown_fanind_follow-up_is_asked_again_and_a_clean_retry_passes", func(t *testing.T) {
		later := withBlockers(list(strings.Replace(followUpJSON, `"B2"`, `"`+strangeID+`"`, 1)), "Ready")
		got, _, err := runReview(t, request(), later, withBlockers("[]", "Ready"))
		if err != nil || got.Verdict != review.Ready || len(got.Blockers) != 0 {
			t.Errorf("Review = %+v, %v; want the clean retry ready", got, err)
		}
	})
	t.Run("VF-67_the_same_unknown_fanind_id_twice_is_unreadable", func(t *testing.T) {
		twice := withBlockers(list(mustFixJSON, asID(mustFixJSON, strangeID), asID(doneJSON, strangeID)), "Not ready")
		got, _, err := runReview(t, earlier(), twice, twice)
		wantHeld(t, got, err)
		out := ledger.Apply(earlier().Ledger, model.BlockerProgress{Rounds: 1}, got.Blockers)
		if s := statusOf(out.Ledger, "B1"); s != model.BlockerOpen {
			t.Errorf("ledger B1 = %q, want the earlier open blocker still open: %+v", s, out.Ledger)
		}
	})
	for name, entry := range map[string]string{
		"an_owner-decision": strings.Replace(mustFixJSON, `"must-fix"`, `"owner-decision"`, 1),
		"a_follow-up_beside_an_owner-decision": strings.Replace(followUpJSON, `"B2"`, `"B1"`, 1) + "," +
			strings.Replace(asID(mustFixJSON, "B2"), `"must-fix"`, `"owner-decision"`, 1),
	} {
		t.Run("VF-67_a_done_must-fix_named_again_as_"+name+"_in_a_held_review_opens_again_as_must-fix",
			func(t *testing.T) {
				req := request()
				done := wantMustFix
				done.Status = model.BlockerDone
				req.Ledger = []model.Blocker{done}
				spec := strings.Replace(followUpJSON, `"B2"`, `"`+model.BlockerDecisionSpec+`"`, 1)
				body := withBlockers(list(entry, spec), "Not ready")
				got, _, err := runReview(t, req, body, body)
				if err != nil || got.Verdict != review.NotReady || !got.Held {
					t.Fatalf("Review = %+v, %v; want held not ready", got, err)
				}
				out := ledger.Apply(req.Ledger, model.BlockerProgress{Rounds: 1}, got.Blockers)
				at := slices.IndexFunc(out.Ledger, func(b model.Blocker) bool { return b.ID == "B1" })
				if at < 0 || !out.Ledger[at].Open() || out.Ledger[at].Class != model.BlockerMustFix {
					t.Errorf("ledger = %+v, want B1 open again as must-fix", out.Ledger)
				}
			})
	}
	weakToStrong := []model.BlockerClass{model.BlockerOwnerDecision, model.BlockerDescription, model.BlockerMustFix,
		model.BlockerCritical}
	for li, held := range weakToStrong {
		for _, class := range weakToStrong[li+1:] {
			for _, status := range []model.BlockerStatus{model.BlockerDone, model.BlockerOpen} {
				entry := strings.Replace(mustFixJSON, `"must-fix"`, `"`+string(class)+`"`, 1)
				for name, entries := range map[string]string{
					"alone": entry,
					"beside_an_owner-decision": entry + "," + strings.Replace(asID(mustFixJSON, "B2"), `"must-fix"`,
						`"owner-decision"`, 1),
				} {
					t.Run(fmt.Sprintf("VF-67_a_%s_%s_named_as_%s_%s_in_a_held_review_stays_%s", status, held, class, name,
						class), func(t *testing.T) {
						req := request()
						l := wantMustFix
						l.Class, l.Status = held, status
						req.Ledger = []model.Blocker{l}
						spec := strings.Replace(followUpJSON, `"B2"`, `"`+model.BlockerDecisionSpec+`"`, 1)
						body := withBlockers(list(entries, spec), "Not ready")
						got, _, err := runReview(t, req, body, body)
						if err != nil || got.Verdict != review.NotReady || !got.Held {
							t.Fatalf("Review = %+v, %v; want held not ready", got, err)
						}
						out := ledger.Apply(req.Ledger, model.BlockerProgress{Rounds: 1}, got.Blockers)
						if !openAtLeast(out.Ledger, class) {
							t.Errorf("ledger = %+v, want an open %s", out.Ledger, class)
						}
					})
				}
			}
		}
	}
	for li, done := range weakToStrong {
		for _, class := range weakToStrong[li+1:] {
			t.Run(fmt.Sprintf("OC-85_a_done_%s_named_as_%s_without_the_marker_in_a_finished_review_stays_%s", done,
				class, class), func(t *testing.T) {
				req := request()
				l := wantMustFix
				l.Class, l.Status = done, model.BlockerDone
				req.Ledger = []model.Blocker{l}
				late := withBlockers(list(strings.Replace(mustFixJSON, `"must-fix"`, `"`+string(class)+`"`, 1)),
					"Not ready")
				own := withBlockers(list(strings.Replace(asID(mustFixJSON, "B9"), `"must-fix"`, `"owner-decision"`, 1)),
					"Not ready")
				rr := testutil.NewRecordingRunner(t)
				scriptOK(rr, testutil.Reply{Stdout: okJSON})
				f := newForge(nil, []forge.Comment{comment(9, own)})
				unmarked := func(string) []forge.Comment { return []forge.Comment{comment(20, late)} }
				got, err := newSetup(rr, f).reviewerOn(markedLate{f, unmarked}).Review(context.Background(), req)
				if err != nil || got.Verdict != review.NotReady || got.Held {
					t.Fatalf("Review = %+v, %v; want a finished not ready", got, err)
				}
				rr.Done()
				out := ledger.Apply(req.Ledger, model.BlockerProgress{Rounds: 1}, got.Blockers)
				if !openAtLeast(out.Ledger, class) {
					t.Errorf("ledger = %+v, want an open %s", out.Ledger, class)
				}
			})
		}
	}
	t.Run("VF-67_a_known_fanind_id_is_read_as_on_main", func(t *testing.T) {
		req := request()
		own := wantMustFix
		own.ID = strangeID
		req.Ledger = []model.Blocker{own}
		got, _, err := runReview(t, req, withBlockers(list(asID(doneJSON, strangeID)), "Ready"))
		if err != nil || got.Verdict != review.Ready || statusOf(got.Blockers, strangeID) != model.BlockerDone {
			t.Errorf("Review = %+v, %v; want ready with %s done", got, err, strangeID)
		}
	})
}
