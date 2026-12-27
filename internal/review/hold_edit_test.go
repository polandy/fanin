package review_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// see SCENARIOS OC-85, OC-50
func TestEditedObjectionIsNotAcceptedOC85(t *testing.T) {
	other := strings.Replace(bareNotReadyBody, "lacks a test", "deletes user data", 1)
	// reviewed is a review during which the unmarked comment 8 changes from before to after. It posts a marked not ready
	// with the blocker B1 when finished is set and times out otherwise.
	reviewed := func(t *testing.T, known []model.Blocker, before, after string, finished bool) []model.Blocker {
		t.Helper()
		rr := testutil.NewRecordingRunner(t)
		last := testutil.Reply{Err: runtime.ErrTimeout}
		if finished {
			last = testutil.Reply{Stdout: okJSON}
		}
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, last)
		f := newForge([]forge.Comment{comment(8, before)}, []forge.Comment{comment(8, after)})
		f.noMarks = true
		late := func(string) []forge.Comment { return nil }
		if finished {
			late = markedAt(2, notReadyBody)
		}
		s := newSetup(rr, f)
		s.texts = review.Texts(t.TempDir())
		req := request()
		req.Ledger = known
		got, err := s.reviewerOn(markedLate{f, late}).Review(context.Background(), req)
		if err != nil || got.Verdict != review.NotReady || got.Held == finished {
			t.Fatalf("Review = %+v, %v; want not ready, finished = %t", got, err, finished)
		}
		return got.Blockers
	}
	standIn := func(t *testing.T, blockers []model.Blocker) model.Blocker {
		t.Helper()
		at := slices.IndexFunc(blockers, func(b model.Blocker) bool { return strings.HasPrefix(b.ID, review.HeldPrefix) })
		if at < 0 {
			t.Fatalf("blockers = %+v, want one %s", blockers, review.HeldPrefix)
		}
		return blockers[at]
	}
	for name, tc := range map[string]struct {
		status   model.BlockerStatus
		again    string // the comment after the edit during the second review
		finished bool
	}{
		"an_accepted_one_edited_to_another_in_a_held_review":     {model.BlockerAccepted, other, false},
		"an_accepted_one_edited_to_another_in_a_finished_review": {model.BlockerAccepted, other, true},
		"an_accepted_one_raised_again":                           {model.BlockerAccepted, bareNotReadyBody, false},
		"a_done_one_edited_to_another":                           {model.BlockerDone, other, false},
		"a_done_one_raised_again":                                {model.BlockerDone, bareNotReadyBody, false},
	} {
		t.Run("OC-85_an_objection_never_reuses_the_ID_of_"+name, func(t *testing.T) {
			first := standIn(t, reviewed(t, nil, "Looking.", bareNotReadyBody, false))
			first.Status = tc.status
			b1 := wantMustFix
			b1.Status = model.BlockerAccepted
			known := []model.Blocker{b1, first}

			blockers := reviewed(t, known, "Looking again.", tc.again, tc.finished)
			if again := standIn(t, blockers); again.ID == first.ID {
				t.Errorf("the objection has the ID %s, which is %s", again.ID, tc.status)
			}
			if o := ledger.Apply(known, model.BlockerProgress{Rounds: 1}, blockers); !slices.ContainsFunc(o.Ledger,
				func(b model.Blocker) bool { return b.Open() && b.Class == model.BlockerMustFix }) {
				t.Errorf("ledger = %+v, want the new objection to block", o.Ledger)
			}
		})
	}
	t.Run("OC-85_an_objection_that_stands_keeps_its_ID_and_another_gets_its_own", func(t *testing.T) {
		first := standIn(t, reviewed(t, nil, "Looking.", bareNotReadyBody, false))
		if again := standIn(t, reviewed(t, []model.Blocker{first}, "Looking again.", bareNotReadyBody, false)); again.ID != first.ID {
			t.Errorf("ID = %s, want the open %s", again.ID, first.ID)
		}
		if again := standIn(t, reviewed(t, []model.Blocker{first}, "Looking again.", other, false)); again.ID == first.ID {
			t.Errorf("the edited objection has the ID %s of the open one", again.ID)
		}
	})
}
