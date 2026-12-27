package review_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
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
		if !errors.Is(err, review.ErrUnreadable) || got.Verdict == review.Ready {
			t.Fatalf("Review = %+v, %v; want ErrUnreadable and no pass", got, err)
		}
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
		if _, _, err := runReview(t, request(), alone, withBlockers("[]", "Ready")); !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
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
		if _, _, err := runReview(t, earlier(), twice, twice); !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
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
