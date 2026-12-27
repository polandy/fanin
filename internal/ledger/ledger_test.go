package ledger_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS VF-67
func TestPinnedVF67(t *testing.T) {
	for _, tt := range []struct {
		b    model.Blocker
		want bool
	}{
		{blk(model.BlockerDecisionSpec, model.BlockerMustFix, model.BlockerOpen), true},
		{blk(ledger.OwnPrefix+"feature-map-3d993e4d0a1b", model.BlockerMustFix, model.BlockerOpen), true},
		{blk("B1", model.BlockerCritical, model.BlockerOpen), true},
		{blk("B1", model.BlockerMustFix, model.BlockerOpen), false},
	} {
		if got := ledger.Pinned(tt.b); got != tt.want {
			t.Errorf("Pinned(%s %s) = %v, want %v", tt.b.ID, tt.b.Class, got, tt.want)
		}
	}
}

func blk(id string, class model.BlockerClass, status model.BlockerStatus) model.Blocker {
	return model.Blocker{ID: id, Class: class, Summary: id, Evidence: "a.go:1", Acceptance: "fixed", Status: status}
}

func open(id string) model.Blocker { return blk(id, model.BlockerMustFix, model.BlockerOpen) }
func done(id string) model.Blocker { return blk(id, model.BlockerMustFix, model.BlockerDone) }

func ids(bs []model.Blocker) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.ID)
	}
	return out
}

// see SCENARIOS OC-26
func TestApplyBudget(t *testing.T) {
	tests := []struct {
		name        string
		prev        []model.Blocker
		st          model.BlockerProgress
		reported    []model.Blocker
		wantCounted bool
		want        model.BlockerProgress
		wantEsc     ledger.Escalation
	}{
		{name: "OC-26_round_one_is_the_baseline", reported: []model.Blocker{open("B1"), open("B2")},
			want: model.BlockerProgress{Rounds: 1}},
		{name: "OC-26_a_shrinking_ledger_uses_no_budget", prev: []model.Blocker{open("B1"), open("B2")},
			st: model.BlockerProgress{Rounds: 1}, reported: []model.Blocker{done("B1"), open("B2")},
			want: model.BlockerProgress{Rounds: 2}},
		{name: "OC-26_progress_resets_the_stalled_count", prev: []model.Blocker{open("B1"), open("B2")},
			st: model.BlockerProgress{Rounds: 2, Stalled: 1}, reported: []model.Blocker{done("B1"), open("B2")},
			want: model.BlockerProgress{Rounds: 3}},
		{name: "OC-27_the_same_open_set_counts", prev: []model.Blocker{open("B1")},
			st: model.BlockerProgress{Rounds: 1}, reported: []model.Blocker{open("B1")}, wantCounted: true,
			want: model.BlockerProgress{Rounds: 2, Stalled: 1}},
		{name: "OC-27_two_rounds_without_progress_escalate", prev: []model.Blocker{open("B1")},
			st: model.BlockerProgress{Rounds: 2, Stalled: 1}, reported: []model.Blocker{open("B1")}, wantCounted: true,
			want: model.BlockerProgress{Rounds: 3, Stalled: 2}, wantEsc: ledger.EscalationStalled},
		{name: "OC-27_a_swapped_blocker_is_no_progress", prev: []model.Blocker{open("B1")},
			st:       model.BlockerProgress{Rounds: 1},
			reported: []model.Blocker{done("B1"), withDiff(open("B2"))}, wantCounted: true,
			want: model.BlockerProgress{Rounds: 2, Stalled: 1}},
		{name: "OC-27_the_sixth_round_with_open_blockers_escalates", prev: []model.Blocker{open("B1"), open("B2")},
			st: model.BlockerProgress{Rounds: 5}, reported: []model.Blocker{done("B1"), open("B2")},
			want: model.BlockerProgress{Rounds: 6}, wantEsc: ledger.EscalationCap},
		{name: "OC-27_the_sixth_round_that_clears_the_ledger_does_not_escalate", prev: []model.Blocker{open("B1")},
			st: model.BlockerProgress{Rounds: 5}, reported: []model.Blocker{done("B1")},
			want: model.BlockerProgress{Rounds: 6}},
		{name: "OC-27_a_clean_round_never_escalates", prev: []model.Blocker{done("B1")},
			st: model.BlockerProgress{Rounds: 3, Stalled: 1}, reported: []model.Blocker{done("B1")},
			want: model.BlockerProgress{Rounds: 4, Stalled: 1}},
		{name: "OC-26_an_unmentioned_open_blocker_stays_open", prev: []model.Blocker{open("B1")},
			st: model.BlockerProgress{Rounds: 1}, reported: nil, wantCounted: true,
			want: model.BlockerProgress{Rounds: 2, Stalled: 1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ledger.Apply(tc.prev, tc.st, tc.reported)
			if got.Counted != tc.wantCounted {
				t.Errorf("Counted = %v, want %v", got.Counted, tc.wantCounted)
			}
			if diff := cmp.Diff(tc.want, got.Progress); diff != "" {
				t.Errorf("Progress mismatch (-want +got):\n%s", diff)
			}
			if got.Escalate != tc.wantEsc {
				t.Errorf("Escalate = %q, want %q", got.Escalate, tc.wantEsc)
			}
		})
	}
}

func withDiff(b model.Blocker) model.Blocker {
	b.InFixDiff = true
	return b
}

// see SCENARIOS OC-25
func TestApplyLateFindings(t *testing.T) {
	prev := []model.Blocker{open("B1")}
	st := model.BlockerProgress{Rounds: 1}
	tests := []struct {
		name       string
		late       model.Blocker
		wantClass  model.BlockerClass
		wantDemote bool
	}{
		{name: "OC-25_outside_the_fix_diff_becomes_follow_up", late: open("B2"),
			wantClass: model.BlockerFollowUp, wantDemote: true},
		{name: "OC-25_in_the_fix_diff_is_admitted", late: withDiff(open("B2")), wantClass: model.BlockerMustFix},
		{name: "OC-25_critical_is_admitted", late: blk("B2", model.BlockerCritical, model.BlockerOpen),
			wantClass: model.BlockerCritical},
		{name: "OC-25_a_quoted_project_rule_is_admitted", late: func() model.Blocker {
			b := open("B2")
			b.RuleQuote = "No `_ = f()` on an error that matters."
			return b
		}(), wantClass: model.BlockerMustFix},
		{name: "OC-25_an_owner_decision_outside_the_diff_becomes_follow_up",
			late:      blk("B2", model.BlockerOwnerDecision, model.BlockerOpen),
			wantClass: model.BlockerFollowUp, wantDemote: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ledger.Apply(prev, st, []model.Blocker{open("B1"), tc.late})
			var late model.Blocker
			for _, b := range got.Ledger {
				if b.ID == "B2" {
					late = b
				}
			}
			if late.Class != tc.wantClass {
				t.Errorf("class of B2 = %q, want %q", late.Class, tc.wantClass)
			}
			if got := slices.Contains(got.Demoted, "B2"); got != tc.wantDemote {
				t.Errorf("B2 demoted = %v, want %v", got, tc.wantDemote)
			}
		})
	}
	t.Run("OC-25_round_one_admits_every_class", func(t *testing.T) {
		got := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{open("B1"),
			blk("B2", model.BlockerOwnerDecision, model.BlockerOpen), blk("B3", model.BlockerFollowUp, model.BlockerOpen)})
		if len(got.Demoted) != 0 {
			t.Errorf("Demoted = %v, want none", got.Demoted)
		}
		if diff := cmp.Diff([]string{"B2"}, ids(got.Decisions)); diff != "" {
			t.Errorf("Decisions (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"B3"}, ids(got.FollowUps)); diff != "" {
			t.Errorf("FollowUps (-want +got):\n%s", diff)
		}
	})
	t.Run("OC-25_a_known_blocker_keeps_its_class", func(t *testing.T) {
		got := ledger.Apply(prev, st, []model.Blocker{blk("B1", model.BlockerFollowUp, model.BlockerDone)})
		if got.Ledger[0].Class != model.BlockerMustFix || got.Ledger[0].Status != model.BlockerDone {
			t.Errorf("B1 = %+v, want must-fix and done", got.Ledger[0])
		}
		if len(got.FollowUps) != 0 {
			t.Errorf("FollowUps = %v, want none for a known blocker", ids(got.FollowUps))
		}
	})
}

// see SCENARIOS OC-50
func TestApplyOwnerAccepted(t *testing.T) {
	t.Run("OC-50_a_blocker_the_owner_accepted_stays_accepted_when_a_review_reports_it_open", func(t *testing.T) {
		prev := []model.Blocker{blk("B1", model.BlockerMustFix, model.BlockerAccepted), open("B2")}
		out := ledger.Apply(prev, model.BlockerProgress{Rounds: 1}, []model.Blocker{open("B1"), done("B2")})
		want := []model.BlockerStatus{model.BlockerAccepted, model.BlockerDone}
		var got []model.BlockerStatus
		for _, b := range out.Ledger {
			got = append(got, b.Status)
		}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("statuses (-want +got):\n%s", d)
		}
		if out.Escalate != ledger.EscalationNone || out.Counted {
			t.Errorf("outcome = %+v, want no escalation and no counted round", out)
		}
	})
}

// see SCENARIOS OC-62
func TestApplyRefreshesEvidence(t *testing.T) {
	stale := open("B1")
	stale.Evidence = "broken (source first changes in 87eb96d6fd09)"
	fresh := open("B1")
	fresh.Summary, fresh.Acceptance, fresh.Class = "reworded", "moved goalpost", model.BlockerFollowUp
	fresh.Evidence = "broken (tests and source first change together in 60bf53a0cf88)"
	t.Run("OC-62_a_known_blocker_takes_the_evidence_of_the_latest_round", func(t *testing.T) {
		got := ledger.Apply([]model.Blocker{stale}, model.BlockerProgress{Rounds: 1}, []model.Blocker{fresh}).Ledger[0]
		want := stale
		want.Evidence = fresh.Evidence
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("B1 (-want +got):\n%s", d)
		}
	})
	t.Run("OC-62_an_owner_accepted_blocker_keeps_its_evidence", func(t *testing.T) {
		acc := stale
		acc.Status = model.BlockerAccepted
		got := ledger.Apply([]model.Blocker{acc}, model.BlockerProgress{Rounds: 1}, []model.Blocker{fresh}).Ledger[0]
		if d := cmp.Diff(acc, got); d != "" {
			t.Errorf("B1 (-want +got):\n%s", d)
		}
	})
	t.Run("OC-62_a_blocker_the_round_leaves_out_keeps_its_evidence", func(t *testing.T) {
		got := ledger.Apply([]model.Blocker{stale}, model.BlockerProgress{Rounds: 1}, nil).Ledger[0]
		if d := cmp.Diff(stale, got); d != "" {
			t.Errorf("B1 (-want +got):\n%s", d)
		}
	})
}

// see SCENARIOS OC-66
func TestApplyEvidenceHead(t *testing.T) {
	stale := open("B1")
	stale.Head = "h1"
	fresh := open("B1")
	fresh.Evidence, fresh.Head = "x.go:2 on h2", "h2"
	t.Run("OC-66_a_known_blocker_takes_the_head_of_its_new_evidence", func(t *testing.T) {
		got := ledger.Apply([]model.Blocker{stale}, model.BlockerProgress{Rounds: 1}, []model.Blocker{fresh}).Ledger[0]
		if got.Head != "h2" || got.Evidence != fresh.Evidence {
			t.Errorf("OC-66: B1 = %+v, want the evidence and head h2 of the latest round", got)
		}
	})
	t.Run("OC-66_a_blocker_the_round_leaves_out_keeps_the_head_of_its_evidence", func(t *testing.T) {
		got := ledger.Apply([]model.Blocker{stale}, model.BlockerProgress{Rounds: 1}, nil).Ledger[0]
		if got.Head != "h1" {
			t.Errorf("OC-66: B1 head = %q, want h1, the head its evidence names", got.Head)
		}
	})
}

// raised is blocker id as fanind itself raises it: must-fix, open and marked.
func raised(id string) model.Blocker {
	b := open(id)
	b.Summary, b.Fanind = "fanind: "+id, true
	return b
}

// see SCENARIOS VF-67
func TestApplyOwnBlocker(t *testing.T) {
	const fm = ledger.OwnPrefix + "feature-map-3d993e4d0a1b"
	st := model.BlockerProgress{Rounds: 1}
	for _, id := range []string{fm, model.BlockerDecisionSpec} {
		t.Run("VF-67_fanind's_raise_wins_over_a_reviewer_entry_of_its_id_"+id, func(t *testing.T) {
			for _, prev := range []model.Blocker{blk(id, model.BlockerFollowUp, model.BlockerOpen),
				blk(id, model.BlockerOwnerDecision, model.BlockerAccepted), blk(id, model.BlockerMustFix, model.BlockerDone)} {
				got := ledger.Apply([]model.Blocker{prev}, st, []model.Blocker{raised(id)})
				if len(got.Ledger) != 1 {
					t.Fatalf("ledger = %v, want only %s", ids(got.Ledger), id)
				}
				b := got.Ledger[0]
				if b.Class != model.BlockerMustFix || !b.Open() || !b.Fanind || b.Summary != "fanind: "+id {
					t.Errorf("%s %s %s = %+v, want fanind's open must-fix", id, prev.Class, prev.Status, b)
				}
			}
		})
		t.Run("VF-67_an_owner_acceptance_of_fanind's_own_blocker_stays_"+id, func(t *testing.T) {
			acc := raised(id)
			acc.Status = model.BlockerAccepted
			got := ledger.Apply([]model.Blocker{acc}, st, []model.Blocker{raised(id)})
			if d := cmp.Diff([]model.Blocker{acc}, got.Ledger); d != "" {
				t.Errorf("ledger (-want +got):\n%s", d)
			}
		})
		t.Run("VF-67_a_review_closes_fanind's_own_blocker_fanind_no_longer_raises_"+id, func(t *testing.T) {
			got := ledger.Apply([]model.Blocker{raised(id)}, st, []model.Blocker{done(id)})
			if b := got.Ledger[0]; b.ID != id || b.Status != model.BlockerDone || !b.Fanind {
				t.Errorf("%s = %+v, want fanind's blocker done", id, b)
			}
		})
		t.Run("VF-67_a_reviewer_entry_of_a_fanind_id_fanind_never_raised_is_kept_under_another_id_"+id, func(t *testing.T) {
			got := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{blk(id, model.BlockerFollowUp, model.BlockerOpen)})
			if d := cmp.Diff([]string{ledger.ReviewerID(id)}, ids(got.Ledger)); d != "" {
				t.Errorf("ledger (-want +got):\n%s", d)
			}
			if ledger.Pinned(got.Ledger[0]) {
				t.Errorf("%s is pinned, want the reviewer's entry unpinned", got.Ledger[0].ID)
			}
			next := ledger.Apply(got.Ledger, st, []model.Blocker{raised(id)})
			if d := cmp.Diff([]string{ledger.ReviewerID(id), id}, ids(next.Ledger)); d != "" {
				t.Errorf("ledger after fanind's raise (-want +got):\n%s", d)
			}
			if b := next.Ledger[1]; b.Class != model.BlockerMustFix || !b.Open() || !b.Fanind {
				t.Errorf("%s = %+v, want fanind's open must-fix", id, b)
			}
		})
	}
}

// see SCENARIOS VF-67
func TestApplyRenamedIDNeverLosesAStrongerEntryVF67(t *testing.T) {
	st := model.BlockerProgress{Rounds: 1}
	spec := model.BlockerDecisionSpec
	followUp := blk(spec, model.BlockerFollowUp, model.BlockerOpen)
	for _, taken := range []string{ledger.ReviewerPrefix + spec, ledger.ReviewerID(spec)} {
		mustFix := open(taken)
		t.Run("VF-67_one_review_keeps_the_open_must-fix_beside_a_renamed_follow-up_"+taken, func(t *testing.T) {
			for _, rep := range [][]model.Blocker{{followUp, mustFix}, {mustFix, followUp}} {
				got := ledger.Apply(nil, model.BlockerProgress{}, rep)
				if b := find(got.Ledger, taken); b.Class != model.BlockerMustFix || !b.Open() {
					t.Errorf("reported %v: %s = %+v, want the open must-fix", ids(rep), taken, b)
				}
			}
		})
		t.Run("VF-67_a_renamed_done_entry_never_closes_a_known_open_must-fix_"+taken, func(t *testing.T) {
			for _, rep := range [][]model.Blocker{{mustFix, done(spec)}, {done(spec), mustFix}} {
				got := ledger.Apply([]model.Blocker{mustFix}, st, rep)
				if b := find(got.Ledger, taken); b.Class != model.BlockerMustFix || !b.Open() {
					t.Errorf("reported %v: %s = %+v, want the open must-fix", ids(rep), taken, b)
				}
			}
		})
	}
}

// see SCENARIOS VF-67
func TestApplyRenamedIDKeepsTheAdmittedEntryVF67(t *testing.T) {
	st := model.BlockerProgress{Rounds: 1}
	spec := model.BlockerDecisionSpec
	for _, class := range []model.BlockerClass{model.BlockerMustFix, model.BlockerOwnerDecision} {
		taken := blk(ledger.ReviewerID(spec), class, model.BlockerOpen)
		renamed := blk(spec, class, model.BlockerOpen)
		renamed.InFixDiff = true
		t.Run("VF-67_a_renamed_entry_in_the_fix_diff_keeps_the_"+string(class)+"_admitted", func(t *testing.T) {
			for _, rep := range [][]model.Blocker{{taken, renamed}, {renamed, taken}} {
				got := ledger.Apply(nil, st, rep)
				b := find(got.Ledger, taken.ID)
				if b.Class != class || !b.Open() || !b.InFixDiff || len(got.Demoted) != 0 {
					t.Errorf("reported %v: %s = %+v, demoted %v; want an open %s in the fix diff", ids(rep), taken.ID, b,
						got.Demoted, class)
				}
				if class == model.BlockerOwnerDecision && (len(got.Decisions) != 1 || got.Decisions[0].ID != taken.ID) {
					t.Errorf("reported %v: decisions = %v, want %s put to the owner", ids(rep), ids(got.Decisions), taken.ID)
				}
			}
		})
	}
	t.Run("VF-67_a_rule_quote_of_either_entry_is_kept", func(t *testing.T) {
		taken := open(ledger.ReviewerID(spec))
		quoted := open(spec)
		quoted.RuleQuote = "CLAUDE.md: fail closed"
		for _, rep := range [][]model.Blocker{{taken, quoted}, {quoted, taken}} {
			b := find(ledger.Apply(nil, st, rep).Ledger, taken.ID)
			if b.RuleQuote != quoted.RuleQuote || b.Class != model.BlockerMustFix || !b.Open() {
				t.Errorf("reported %v: %s = %+v, want the open must-fix with the rule quote", ids(rep), taken.ID, b)
			}
		}
	})
}

// see SCENARIOS VF-67
func TestApplyMergeKeepsTheStrongerImpactVF67(t *testing.T) {
	spec := model.BlockerDecisionSpec
	for _, tc := range []struct{ weak, strong model.BlockerImpact }{
		{"", model.ImpactUntestedBehaviour},
		{model.ImpactUntestedBehaviour, model.ImpactWrongBehaviour},
	} {
		taken := open(ledger.ReviewerID(spec))
		taken.Impact = tc.weak
		renamed := open(spec)
		renamed.Impact = tc.strong
		for _, rep := range [][]model.Blocker{{taken, renamed}, {renamed, taken}} {
			if b := find(ledger.Apply(nil, model.BlockerProgress{}, rep).Ledger, taken.ID); b.Impact != tc.strong {
				t.Errorf("reported %v: %s impact = %q, want %q", ids(rep), taken.ID, b.Impact, tc.strong)
			}
		}
	}
}

// see SCENARIOS VF-67
func TestApplyMergeKeepsTheHigherClassVF67(t *testing.T) {
	spec := model.BlockerDecisionSpec
	taken := blk(ledger.ReviewerID(spec), model.BlockerFollowUp, model.BlockerOpen)
	for _, rep := range [][]model.Blocker{{taken, done(spec)}, {done(spec), taken}} {
		if b := find(ledger.Apply(nil, model.BlockerProgress{}, rep).Ledger, taken.ID); b.Class != model.BlockerMustFix || !b.Open() {
			t.Errorf("reported %v: %s = %+v, want an open must-fix", ids(rep), taken.ID, b)
		}
	}
}

// see SCENARIOS VF-67
func TestReviewerIDVF67(t *testing.T) {
	long := ledger.OwnPrefix + "feature-map-0123456789ab"
	for _, id := range []string{model.BlockerDecisionSpec, long} {
		got := ledger.ReviewerID(id)
		if len(got) > 32 || got != ledger.ReviewerID(id) || !strings.HasPrefix(got, ledger.ReviewerPrefix) {
			t.Errorf("ReviewerID(%s) = %q, want a stable ID of at most 32 characters with %s", id, got, ledger.ReviewerPrefix)
		}
	}
	if ledger.ReviewerID(model.BlockerDecisionSpec) == ledger.ReviewerID(long) {
		t.Errorf("ReviewerID gives two IDs the same %q", ledger.ReviewerID(long))
	}
}

func find(bs []model.Blocker, id string) model.Blocker {
	for _, b := range bs {
		if b.ID == id {
			return b
		}
	}
	return model.Blocker{}
}
