package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// ownFeatureMap is the ID of fanind's feature map blocker for one invalid map.
const ownFeatureMap = ledger.OwnPrefix + "feature-map-3d993e4d0a1b"

// raisedBlocker is blocker id as fanind raises it itself: an open, marked must-fix.
func raisedBlocker(id string) model.Blocker {
	b := openBlocker(id, model.BlockerMustFix)
	b.Fanind, b.RuleQuote = true, "fanind checks this itself"
	return b
}

// ledgerEntry is blocker id of the ledger of the rig's PR.
func (r *mergeRig) ledgerEntry(id string) model.Blocker {
	r.t.Helper()
	for _, b := range r.ledgerOf(prNumber) {
		if b.ID == id {
			return b
		}
	}
	r.t.Fatalf("no blocker %s in the ledger %+v", id, r.ledgerOf(prNumber))
	return model.Blocker{}
}

// wantRaised fails unless blocker id stands in the ledger as fanind's open must-fix.
func (r *mergeRig) wantRaised(id string) {
	r.t.Helper()
	if b := r.ledgerEntry(id); b.Class != model.BlockerMustFix || !b.Open() || !b.Fanind {
		r.t.Errorf("%s = %+v, want fanind's open must-fix", id, b)
	}
}

// see SCENARIOS VF-64
func TestOwnBlockerLedgerVF64(t *testing.T) {
	parallel(t)
	for _, id := range []string{ownFeatureMap, model.BlockerDecisionSpec} {
		t.Run("VF-64_a_reviewer_follow-up_of_fanind's_id_does_not_hold_back_fanind's_later_blocker_"+id, func(t *testing.T) {
			r, _ := blockerRig(t,
				[]model.Blocker{openBlocker(id, model.BlockerFollowUp), openBlocker("B1", model.BlockerMustFix)},
				[]model.Blocker{raisedBlocker(id), doneBlocker("B1")})
			r.start()
			run := r.startPR("a1", "")
			r.blockerRound(run, 1)
			r.blockerRound(run, 2)
			r.wantRaised(id)
			if b := r.ledgerEntry(ledger.ReviewerPrefix + id); b.Class != model.BlockerFollowUp || b.Fanind {
				t.Errorf("reviewer entry = %+v, want its follow-up under its own id", b)
			}
			r.noMerge()
		})
	}
	t.Run("VF-64_an_owner_accepted_reviewer_entry_of_fanind's_id_does_not_accept_fanind's_later_blocker", func(t *testing.T) {
		r, _ := blockerRig(t,
			[]model.Blocker{openBlocker(ownFeatureMap, model.BlockerOwnerDecision),
				openBlocker("B2", model.BlockerMustFix)},
			[]model.Blocker{raisedBlocker(ownFeatureMap), doneBlocker("B2")})
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.blockerRound(run, 2)
		r.wantRaised(ownFeatureMap)
		if got := r.statusOf(prNumber, ledger.ReviewerPrefix+ownFeatureMap); got != model.BlockerAccepted {
			t.Errorf("reviewer entry = %s, want %s", got, model.BlockerAccepted)
		}
		r.noMerge()
	})
	t.Run("VF-64_an_owner_acceptance_of_fanind's_own_blocker_holds_for_the_same_map", func(t *testing.T) {
		accept := raisedBlocker(ownFeatureMap)
		accept.Class = model.BlockerOwnerDecision
		r, _ := blockerRig(t,
			[]model.Blocker{accept, openBlocker("B2", model.BlockerMustFix)},
			[]model.Blocker{raisedBlocker(ownFeatureMap), openBlocker("B2", model.BlockerMustFix)})
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.blockerRound(run, 2)
		if b := r.ledgerEntry(ownFeatureMap); b.Status != model.BlockerAccepted || !b.Fanind {
			t.Errorf("%s = %+v, want fanind's blocker still accepted", ownFeatureMap, b)
		}
	})
}
