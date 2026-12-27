package review_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	blockerID    = "fanind-decision-spec"
	specDoc      = "docs/dev/spec/owner.md"
	decisionItem = "Two policies, autopilot and ask: [owner spec](" + specDoc + "#policies)"
	decisionBody = "## Summary\n\nAdds policies.\n\n## Decisions (self)\n\n1. " + decisionItem +
		"\n\n## Test plan\n\n- make ci\n"
)

// decisionSetup is a review without render checks of a PR with body and files.
func decisionSetup(t *testing.T, body string, files []string, comments ...[]forge.Comment) *renderSetup {
	t.Helper()
	r := newRenderSetup(t, comments...)
	r.s.cfg.Render = nil
	r.parents = true
	r.f.pr.Body = body
	r.f.prFiles = files
	return r
}

// TestReviewDecisionSpecOC52 covers SCENARIOS OC-52: a self-taken decision needs a spec change in the same PR.
func TestReviewDecisionSpecOC52(t *testing.T) {
	t.Run("OC-52_a_decision_without_a_spec_diff_is_flagged", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, notReadyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		if _, err := r.review(); err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		first := promptOf(t, r.rr, 0)
		for _, want := range []string{review.DecisionSpecHeader, "- " + decisionItem, "must-fix blocker with the id `" + model.BlockerDecisionSpec,
			"already states it"} {
			if !strings.Contains(first, want) {
				t.Errorf("prompt lacks %q:\n%s", want, first)
			}
		}
	})
	t.Run("OC-52_a_ready_verdict_becomes_not_ready_with_the_blocker", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil {
			t.Fatalf("Review: %v, want a not-ready verdict, never an unreadable review", err)
		}
		r.rr.Done()
		if errors.Is(err, review.ErrUnreadable) {
			t.Errorf("err = %v, want none", err)
		}
		if got.Verdict != review.NotReady {
			t.Errorf("verdict = %q, want %q", got.Verdict, review.NotReady)
		}
		if len(got.Blockers) != 1 || got.Blockers[0].Class != model.BlockerMustFix || !got.Blockers[0].Open() ||
			!strings.Contains(got.Blockers[0].Summary, decisionItem) {
			t.Errorf("blockers = %+v, want one open must-fix naming %q", got.Blockers, decisionItem)
		}
		if !strings.Contains(got.Text, decisionItem) {
			t.Errorf("text = %q, want it to name the decision", got.Text)
		}
	})
	t.Run("OC-52_a_decision_with_its_spec_diff_passes", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go", specDoc}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		if got.Verdict != review.Ready {
			t.Errorf("verdict = %q, want %q", got.Verdict, review.Ready)
		}
		if p := promptOf(t, r.rr, 0); strings.Contains(p, review.DecisionSpecHeader) {
			t.Errorf("prompt flags a decision whose spec changed:\n%s", p)
		}
	})
	t.Run("OC-52_a_decision_linking_an_unchanged_spec_is_flagged", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"docs/dev/spec/ui.md"}, nil,
			[]forge.Comment{comment(9, notReadyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		if _, err := r.review(); err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		if p := promptOf(t, r.rr, 0); !strings.Contains(p, review.DecisionSpecHeader) {
			t.Errorf("prompt does not flag the decision:\n%s", p)
		}
	})
	t.Run("OC-52_a_body_without_decisions_adds_nothing", func(t *testing.T) {
		r := decisionSetup(t, "## Summary\n\nNo decisions.\n", []string{"internal/x.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		if _, err := r.review(); err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		if p := promptOf(t, r.rr, 0); strings.Contains(p, review.DecisionSpecHeader) {
			t.Errorf("prompt has the decision section without decisions:\n%s", p)
		}
		if r.f.fileCalls != 0 {
			t.Errorf("Files called %d times without decisions, want 0", r.f.fileCalls)
		}
	})
	t.Run("OC-52_an_unreadable_file_list_posts_nothing", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, nil)
		r.f.filesErr = forge.ErrUnreadable
		r.script()
		if _, err := r.review(); !errors.Is(err, forge.ErrUnreadable) {
			t.Fatalf("err = %v, want forge.ErrUnreadable", err)
		}
		if st := r.f.posted(); len(st) != 0 {
			t.Errorf("statuses = %+v, want none", st)
		}
	})
}

// decisionBlockerBody is a not-ready review that lists fanind's decision blocker itself, without a rule quote.
const decisionBlockerBody = "## PR quality review\n\n- A decision lacks its spec.\n\n```fanin-findings\n[]\n```\n\n" +
	"```fanin-blockers\n[{\"id\":\"" + model.BlockerDecisionSpec + "\",\"class\":\"must-fix\",\"impact\":\"wrong-behaviour\"," +
	"\"summary\":\"decision without spec\",\"evidence\":\"PR body\",\"acceptance\":\"spec linked\",\"status\":\"open\"}]\n```\n\n" +
	"Merge readiness: Not ready"

// TestReviewDecisionBlockerLateRoundOC52 covers SCENARIOS OC-52: fanind's decision blocker first raised after round 1
// is never demoted to a follow-up, also when the reviewer wrote the entry.
func TestReviewDecisionBlockerLateRoundOC52(t *testing.T) {
	for name, after := range map[string]string{"ready": readyBody, "reviewer_entry": decisionBlockerBody} {
		t.Run("OC-52_"+name+"_stays_must-fix_in_round_2", func(t *testing.T) {
			r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go"}, nil,
				[]forge.Comment{comment(9, after)})
			r.script(testutil.Reply{Stdout: okJSON})
			got, err := r.review()
			if err != nil || got.Verdict != review.NotReady {
				t.Fatalf("Review = %+v, %v; want not ready", got, err)
			}
			r.rr.Done()
			out := ledger.Apply(nil, model.BlockerProgress{Rounds: 1}, got.Blockers)
			if len(out.Demoted) != 0 || len(out.Ledger) != 1 || out.Ledger[0].ID != model.BlockerDecisionSpec ||
				out.Ledger[0].Class != model.BlockerMustFix || out.Ledger[0].RuleQuote == "" || !out.Ledger[0].Fanind {
				t.Errorf("round 2 ledger = %+v, demoted %v; want fanind's marked must-fix with a rule quote", out.Ledger,
					out.Demoted)
			}
		})
	}
}

const sameSpecBody = "## Decisions (self)\n\n1. " + decisionItem + "\n2. Ask stays the default, same spec section\n"

// TestReviewFanindBlockerVisibleOC52 covers SCENARIOS OC-52: fanind's own blocker reaches the comment thread, the
// status and the worker's nudge text.
func TestReviewFanindBlockerVisibleOC52(t *testing.T) {
	t.Run("OC-52_the_blocker_is_posted_linked_and_nudged", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		if len(r.f.blockerComments) != 1 {
			t.Fatalf("follow-up comments = %d, want 1", len(r.f.blockerComments))
		}
		body := r.f.blockerComments[0]
		b := got.Blockers[0]
		for _, want := range []string{blockerID, decisionItem, b.Acceptance, "Merge readiness: Not ready"} {
			if !strings.Contains(body, want) {
				t.Errorf("follow-up comment lacks %q:\n%s", want, body)
			}
		}
		nudge, err := review.LatestText([]forge.Comment{comment(9, readyBody), comment(10, body)})
		if err != nil {
			t.Fatalf("LatestText: %v", err)
		}
		for _, want := range []string{blockerID, decisionItem, b.Acceptance} {
			if !strings.Contains(nudge, want) {
				t.Errorf("nudge text lacks %q:\n%s", want, nudge)
			}
		}
		st := r.f.posted()
		if len(st) != 1 || st[0].State != forge.StatusFailure || st[0].Description == review.DescriptionNotReady ||
			!strings.Contains(st[0].Description, "decisions without a spec change") ||
			len([]rune(st[0].Description)) > review.DescriptionLimit || !strings.Contains(st[0].TargetURL, "issuecomment-77") {
			t.Errorf("statuses = %+v, want a failure naming the blocker and linking the follow-up", st)
		}
		for _, want := range []string{blockerID, b.Acceptance} {
			if !strings.Contains(got.Text, want) {
				t.Errorf("result text lacks %q: %q", want, got.Text)
			}
		}
	})
	t.Run("OC-52_a_failed_comment_post_leaves_the_status_naming_the_blocker", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.f.commentPostErr = errors.New("forge down")
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready and no error, never an unreadable review", got, err)
		}
		r.rr.Done()
		res := headGate(t, r.f)
		if res.Verdict != gate.Red || !strings.Contains(res.String(), "decisions without a spec change") {
			t.Errorf("gate = %s, want RED naming the blocker", res)
		}
		if st := r.f.posted(); len(st) != 1 || st[0].TargetURL != commentURL {
			t.Errorf("statuses = %+v, want the review comment as link", st)
		}
	})
}

// TestReviewSameSpecOC52 covers SCENARIOS OC-52: "same spec" continues the previous decision's link.
func TestReviewSameSpecOC52(t *testing.T) {
	t.Run("OC-52_same_spec_after_a_linked_decision_is_linked", func(t *testing.T) {
		r := decisionSetup(t, sameSpecBody, []string{"internal/owner/policy.go", specDoc}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.Ready {
			t.Fatalf("Review = %+v, %v; want ready", got, err)
		}
		r.rr.Done()
	})
	t.Run("OC-52_same_spec_after_an_unlinked_decision_is_flagged", func(t *testing.T) {
		r := decisionSetup(t, sameSpecBody, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.NotReady || !strings.Contains(got.Blockers[0].Summary, "same spec section") {
			t.Fatalf("Review = %+v, %v; want not ready naming both decisions", got, err)
		}
		r.rr.Done()
	})
}

// TestDecisionsOC52 covers SCENARIOS OC-52: the decisions section and the spec-doc rule.
func TestDecisionsOC52(t *testing.T) {
	const one = "one"
	tests := []struct {
		name, body string
		want       []string
	}{
		{"numbered_items", "## Decisions (self)\n\n1. one\n2) two\n", []string{one, "two"}},
		{"bullets_and_continuation", "### decisions (self)\n- one\n  more\n* two\n", []string{"one more", "two"}},
		{"ends_at_next_heading", "## Decisions (self)\n- one\n## Test plan\n- not one\n", []string{one}},
		{"subheading_stays_inside", "## Decisions (self)\n### Spec\n- one\n", []string{one}},
		{"no_section", "## Summary\n- one\n", nil},
		{"empty_section", "## Decisions (self)\n\nNone.\n", nil},
		{"crlf", "## Decisions (self)\r\n- one\r\n", []string{one}},
	}
	for _, tt := range tests {
		t.Run("OC-52_"+tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, review.Decisions(tt.body)); diff != "" {
				t.Errorf("Decisions (-want +got):\n%s", diff)
			}
		})
	}
	specs := []struct {
		file string
		want bool
	}{
		{"docs/dev/spec/owner.md", true},
		{"docs/user/operation.md", true},
		{"doc/design.md", true},
		{"specs/api.md", true},
		{"CONCEPT.md", true},
		{"sub/spec-ui.md", true},
		{"README.md", false},
		{"docs/dev/spec/owner.go", false},
		{"internal/docs/x.go", false},
	}
	for _, s := range specs {
		t.Run("OC-52_spec_doc_"+s.file, func(t *testing.T) {
			if got := review.IsSpecDoc(s.file); got != s.want {
				t.Errorf("IsSpecDoc(%q) = %v, want %v", s.file, got, s.want)
			}
		})
	}
}

// reviewDecided reviews with the run's recorded decisions ds.
func (r *renderSetup) reviewDecided(ds ...string) (review.Result, error) {
	req := request()
	req.Dir, req.Decisions = r.dir, ds
	return r.s.reviewer().Review(context.Background(), req)
}

const (
	recordedQ      = "Two policies or one?"
	noImpactItem   = "Kept the flag name: no spec impact: an internal rename the spec never names"
	noImpactBody   = "## Decisions (self)\n\n1. " + noImpactItem + "\n"
	bareNoImpact   = "## Decisions (self)\n\n1. Kept the name, no spec impact:\n"
	requirementsMD = "docs/requirements.md"
)

// TestReviewRecordedDecisionsOC68 covers SCENARIOS OC-68: every decision the run recorded with fanin_decide is named
// in the PR and reflected in a spec change, or says "no spec impact: <reason>".
func TestReviewRecordedDecisionsOC68(t *testing.T) {
	t.Run("OC-68_a_recorded_decision_without_any_item_is_not_ready", func(t *testing.T) {
		r := decisionSetup(t, "## Summary\n\nNo decisions.\n", []string{"internal/x.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.reviewDecided(recordedQ)
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		r.rr.Done()
		if got.Verdict != review.NotReady || len(got.Blockers) != 1 || got.Blockers[0].ID != blockerID ||
			!strings.Contains(got.Blockers[0].Summary, recordedQ) {
			t.Errorf("Review = %+v, want not ready with %s naming %q", got, blockerID, recordedQ)
		}
		if r.f.fileCalls != 0 {
			t.Errorf("Files called %d times without items, want 0", r.f.fileCalls)
		}
		p := promptOf(t, r.rr, 0)
		for _, want := range []string{"Decisions recorded with fanin_decide", "- " + recordedQ, "no spec impact"} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt lacks %q:\n%s", want, p)
			}
		}
	})
	t.Run("OC-68_a_recorded_decision_with_its_spec_change_passes", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go", specDoc}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.reviewDecided(recordedQ)
		if err != nil || got.Verdict != review.Ready {
			t.Fatalf("Review = %+v, %v; want ready", got, err)
		}
		r.rr.Done()
		if p := promptOf(t, r.rr, 0); strings.Contains(p, review.DecisionSpecHeader) || !strings.Contains(p, recordedQ) {
			t.Errorf("prompt flags a documented decision or lacks the recorded one:\n%s", p)
		}
	})
	t.Run("OC-68_no_spec_impact_with_a_reason_passes", func(t *testing.T) {
		r := decisionSetup(t, noImpactBody, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.reviewDecided(recordedQ)
		if err != nil || got.Verdict != review.Ready {
			t.Fatalf("Review = %+v, %v; want ready", got, err)
		}
		r.rr.Done()
	})
	t.Run("OC-68_no_spec_impact_without_a_reason_is_not_ready", func(t *testing.T) {
		r := decisionSetup(t, bareNoImpact, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.reviewDecided()
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		r.rr.Done()
	})
	t.Run("OC-68_fewer_items_than_recorded_decisions_is_not_ready", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go", specDoc}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.reviewDecided(recordedQ, "Keep the flag?")
		if err != nil || got.Verdict != review.NotReady || !strings.Contains(got.Blockers[0].Summary, "2 decisions recorded") {
			t.Fatalf("Review = %+v, %v; want not ready naming the count", got, err)
		}
		r.rr.Done()
	})
	t.Run("OC-68_the_comment_names_the_unnamed_decisions_as_candidates", func(t *testing.T) {
		body := "## Decisions (self)\n\n1. " + recordedQ + " One: no spec impact: the spec names neither\n"
		r := decisionSetup(t, body, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.reviewDecided(recordedQ, "Keep the flag?")
		if err != nil || got.Verdict != review.NotReady || len(got.Own) != 1 {
			t.Fatalf("Review = %+v, %v; want not ready with fanind's blocker", got, err)
		}
		r.rr.Done()
		const want = "not found there (candidates): Keep the flag?"
		for name, text := range map[string]string{
			"comment": review.BlockerComment(got.Own, nil, got.OwnMissing),
			"summary": got.Own[0].Summary,
		} {
			if !strings.Contains(text, want) || strings.Contains(text, recordedQ) {
				t.Errorf("%s = %q, want only %q as candidate", name, text, want)
			}
		}
	})
	t.Run("OC-68_a_requirements_document_counts_as_spec", func(t *testing.T) {
		if !review.IsSpecDoc(requirementsMD) || !review.IsSpecDoc("REQUIREMENTS.md") {
			t.Errorf("IsSpecDoc(%q) = false, want a requirements document to count", requirementsMD)
		}
	})
}

// TestMissingDecisionsAW66 covers SCENARIOS AW-66: the rule the report and the review share.
func TestMissingDecisionsAW66(t *testing.T) {
	const linked = "Two policies: docs/dev/spec/owner.md"
	files := []string{"docs/dev/spec/owner.md"}
	tests := []struct {
		name, body string
		recorded   []string
		want       []string
	}{
		{"AW-66_complete", "## Decisions (self)\n- " + linked + "\n", []string{recordedQ}, nil},
		{"AW-66_nothing_decided", "## Summary\n", nil, nil},
		{"AW-66_item_without_a_spec_link", "## Decisions (self)\n- Kept the name\n", nil, []string{"Kept the name"}},
		{"AW-66_recorded_and_not_named", "## Summary\n", []string{recordedQ}, []string{"1 decisions recorded with " +
			"fanin_decide, 0 named under Decisions (self); not found there (candidates): " + recordedQ}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, review.MissingDecisions(tt.body, tt.recorded, files)); diff != "" {
				t.Errorf("MissingDecisions (-want +got):\n%s", diff)
			}
		})
	}
}

// forgedBody is a ready review that writes fanind's decision blocker as its own follow-up.
const forgedBody = "## PR quality review\n\n- Fine.\n\n```fanin-findings\n[]\n```\n\n" +
	"```fanin-blockers\n[{\"id\":\"" + model.BlockerDecisionSpec + "\",\"class\":\"follow-up\"," +
	"\"summary\":\"later\",\"evidence\":\"PR body\",\"acceptance\":\"spec linked\",\"status\":\"open\"}]\n```\n\n" +
	"Merge readiness: Ready"

// see SCENARIOS VF-67
func TestReviewOwnMarkVF67(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		files      []string
		wantClass  model.BlockerClass
		wantMark   bool
	}{
		{"VF-67_fanind's_decision_blocker_replaces_the_reviewer's_follow-up_and_carries_the_mark", decisionBody,
			[]string{"internal/owner/policy.go"}, model.BlockerMustFix, true},
		{"VF-67_a_reviewer_entry_of_fanind's_id_stays_the_reviewer's_without_undocumented_decisions", "## Summary\n\nNo decisions.\n",
			[]string{"internal/x.go"}, model.BlockerFollowUp, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := decisionSetup(t, tc.body, tc.files, nil, []forge.Comment{comment(9, forgedBody)})
			r.script(testutil.Reply{Stdout: okJSON})
			got, err := r.review()
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			r.rr.Done()
			if len(got.Blockers) != 1 {
				t.Fatalf("blockers = %+v, want one", got.Blockers)
			}
			if b := got.Blockers[0]; b.Class != tc.wantClass || b.Fanind != tc.wantMark {
				t.Errorf("%s = %s, mark %v; want %s, mark %v", b.ID, b.Class, b.Fanind, tc.wantClass, tc.wantMark)
			}
		})
	}
}

// TestSpecFolderWordsOC52 covers SCENARIOS OC-52: a folder counts when one of its words is docs, doc, spec or specs.
func TestSpecFolderWordsOC52(t *testing.T) {
	tests := []struct {
		file string
		want bool
	}{
		{"dev-docs/prd-addendum/3.31-excursions.md", true},
		{"dev-docs/ui-spec/global-patterns.md", true},
		{"my_specs/x.md", true},
		{"a.doc/x.md", true},
		{"mydocs/x.md", false},
		{"inspect/x.md", false},
		{"dev-docs/x.go", false},
	}
	for _, tt := range tests {
		t.Run("OC-52_folder_words_"+tt.file, func(t *testing.T) {
			if got := review.IsSpecDoc(tt.file); got != tt.want {
				t.Errorf("IsSpecDoc(%q) = %v, want %v", tt.file, got, tt.want)
			}
		})
	}
}

// closedDecisionBody is a not-ready review that sets fanind's decision blocker done beside its own must-fix B1.
const closedDecisionBody = "## PR quality review\n\n- B1.\n\n```fanin-findings\n[]\n```\n\n" +
	"```fanin-blockers\n[{\"id\":\"" + model.BlockerDecisionSpec + "\",\"class\":\"must-fix\",\"impact\":\"wrong-behaviour\"," +
	"\"summary\":\"decision without spec\",\"evidence\":\"PR body\",\"acceptance\":\"spec linked\",\"status\":\"done\"}," +
	"{\"id\":\"B1\",\"class\":\"must-fix\",\"impact\":\"wrong-behaviour\",\"summary\":\"bug\",\"evidence\":\"x.go:1\"," +
	"\"acceptance\":\"fixed\",\"status\":\"open\"}]\n```\n\n" +
	"Merge readiness: Not ready"

// see SCENARIOS VF-67
func TestReviewClosedDecisionBlockerVF67(t *testing.T) {
	t.Run("VF-67_a_reviewer_cannot_close_fanind's_decision_blocker_while_the_decision_lacks_its_spec", func(t *testing.T) {
		r := decisionSetup(t, decisionBody, []string{"internal/owner/policy.go"}, nil,
			[]forge.Comment{comment(9, closedDecisionBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		r.rr.Done()
		i := slices.IndexFunc(got.Blockers, func(b model.Blocker) bool { return b.ID == model.BlockerDecisionSpec })
		if i < 0 || !got.Blockers[i].Open() || !got.Blockers[i].Fanind {
			t.Fatalf("blockers = %+v, want fanind's open decision blocker", got.Blockers)
		}
		if len(got.Own) != 1 || got.Own[0].ID != model.BlockerDecisionSpec || len(r.f.blockerComments) != 1 {
			t.Errorf("own = %+v, comments %d; want the decision blocker announced once", got.Own, len(r.f.blockerComments))
		}
	})
}

// see SCENARIOS VF-67
func TestReviewerRenamedIDParsesInTheNextReviewVF67(t *testing.T) {
	for _, id := range []string{model.BlockerDecisionSpec, ledger.OwnPrefix + "feature-map-0123456789ab"} {
		rep := model.Blocker{ID: id, Class: model.BlockerFollowUp, Summary: "x", Evidence: "a.go:1", Acceptance: "y",
			Status: model.BlockerOpen}
		renamed := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{rep}).Ledger[0].ID
		body := withBlockers("["+strings.Replace(followUpJSON, `"B2"`, `"`+renamed+`"`, 1)+"]", "Not ready")
		got, err := review.ParseBlockers(body, true)
		if err != nil || len(got) != 1 || got[0].ID != renamed {
			t.Errorf("ParseBlockers of %s renamed to %s = %v, %v; want it read back", id, renamed, got, err)
		}
	}
}

// TestMissingDecisionsRejectedLinkOC52 covers SCENARIOS OC-52: a missing decision names the linked path that was
// not accepted and why.
func TestMissingDecisionsRejectedLinkOC52(t *testing.T) {
	const (
		changed   = "dev-docs/ui-spec/global-patterns.md"
		unchanged = "dev-docs/prd-addendum/3.31-excursions.md"
		plainMD   = "notes/todo.md"
	)
	files := []string{changed, plainMD, "README.md", "docs/dev/spec/review.md"}
	const (
		readmeSpec = "docs/dev/spec/README.md"
		shortLink  = "spec/review.md"
	)
	tests := []struct {
		name, item string
		want       []string
	}{
		{"accepted", "Kept it: " + changed, nil},
		{"unchanged", "Kept it: " + unchanged, []string{"Kept it: " + unchanged +
			" [not accepted: " + unchanged + " (no changed file has exactly this path; link the full repo path of a changed file)]"}},
		{"not_a_spec", "Kept it: " + plainMD, []string{"Kept it: " + plainMD +
			" [not accepted: " + plainMD + " (not a spec document)]"}},
		{"readme_in_spec_folder", "Kept it: " + readmeSpec, []string{"Kept it: " + readmeSpec +
			" [not accepted: " + readmeSpec + " (no changed file has exactly this path; link the full repo path of a changed file)]"}},
		{"short_link", "Kept it: " + shortLink, []string{"Kept it: " + shortLink +
			" [not accepted: " + shortLink + " (no changed file has exactly this path; link the full repo path of a changed file)]"}},
		{"no_link", "Kept it", []string{"Kept it"}},
	}
	long := strings.Repeat("word ", review.TextLimit) + unchanged
	tests = append(tests, struct {
		name, item string
		want       []string
	}{"long_decision", long, []string{
		strings.Repeat("word ", review.TextLimit)[:review.TextLimit-len([]rune(longSuffix(unchanged)))] +
			longSuffix(unchanged)}})
	for _, tt := range tests {
		t.Run("OC-52_"+tt.name, func(t *testing.T) {
			got := review.MissingDecisions("## Decisions (self)\n- "+tt.item+"\n", nil, files)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("MissingDecisions (-want +got):\n%s", diff)
			}
		})
	}
}

// longSuffix is the rejected-link suffix of a spec path the PR did not change.
func longSuffix(p string) string {
	return " [not accepted: " + p + " (no changed file has exactly this path; link the full repo path of a changed file)]"
}

// TestMissingDecisionsLongSuffixOC52 covers SCENARIOS OC-52: many rejected links never push an entry past TextLimit.
func TestMissingDecisionsLongSuffixOC52(t *testing.T) {
	var links []string
	for i := range 40 {
		links = append(links, fmt.Sprintf("docs/dev/spec/unchanged-%02d.md", i))
	}
	item := "Kept it: " + strings.Join(links, " ")
	got := review.MissingDecisions("## Decisions (self)\n- "+item+"\n", nil, []string{"notes/todo.md"})
	if len(got) != 1 {
		t.Fatalf("MissingDecisions = %d entries, want 1", len(got))
	}
	if n := len([]rune(got[0])); n > review.TextLimit {
		t.Errorf("entry has %d runes, want at most TextLimit %d", n, review.TextLimit)
	}
	if !strings.Contains(got[0], " [not accepted: docs/dev/spec/unchanged-00.md") {
		t.Errorf("entry %q lacks the start of the rejection suffix", got[0])
	}
}

// doubledBody is a not-ready review that lists one finding under fanind's decision ID and under its reviewer ID.
func doubledBody() string {
	spec, renamed := model.BlockerDecisionSpec, ledger.ReviewerID(model.BlockerDecisionSpec)
	return withBlockers("["+strings.Replace(followUpJSON, `"B2"`, `"`+spec+`"`, 1)+","+
		strings.Replace(mustFixJSON, `"B1"`, `"`+renamed+`"`, 1)+"]", "Not ready")
}

// see SCENARIOS VF-67
func TestReviewOneFindingUnderBothIDsIsUnreadableVF67(t *testing.T) {
	spec, renamed := model.BlockerDecisionSpec, ledger.ReviewerID(model.BlockerDecisionSpec)
	t.Run("VF-67_a_review_naming_a_finding_under_both_ids_is_asked_again", func(t *testing.T) {
		got, rr, err := runReview(t, request(), doubledBody(), withBlockers("["+mustFixJSON+"]", "Not ready"))
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready on the retry", got, err)
		}
		second := string(rr.Calls()[5].Stdin)
		if !strings.Contains(second, review.CorrectionNote) || !strings.Contains(second, spec) ||
			!strings.Contains(second, renamed) {
			t.Errorf("retry prompt does not name %s and %s: %q", spec, renamed, second)
		}
	})
	t.Run("VF-67_a_second_such_review_is_unreadable", func(t *testing.T) {
		if _, _, err := runReview(t, request(), doubledBody(), doubledBody()); !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("VF-67_the_retry_of_such_a_not_ready_review_cannot_be_ready", func(t *testing.T) {
		if _, _, err := runReview(t, request(), doubledBody(), withBlockers("[]", "Ready")); !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("VF-67_both_ids_of_the_ledger_stay_readable", func(t *testing.T) {
		req := request()
		own := model.Blocker{ID: spec, Class: model.BlockerFollowUp, Summary: "s", Evidence: "e", Acceptance: "a",
			Status: model.BlockerOpen, Fanind: true}
		req.Ledger = []model.Blocker{own}
		got, _, err := runReview(t, req, doubledBody())
		if err != nil || len(got.Blockers) != 2 {
			t.Errorf("Review = %+v, %v; want both blockers of a known fanind ID read", got.Blockers, err)
		}
	})
}
