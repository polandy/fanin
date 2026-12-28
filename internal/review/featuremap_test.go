package review_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	verifySkill = "verify-web"
	uiName      = "ui.md"
	featureDir  = ".claude/skills/verify-web/features"
	uiFeature   = "---\nname: ui\npaths:\n  - internal/ui/**\n---\nDrive the UI.\n"
)

// How the second call of a held review fails: an unreadable comment again, or a timeout.
const (
	heldAgain   = "again_unreadable"
	heldTimeout = "timeout"
)

// featureSetup is a render setup without render checks whose worktree checkout holds the given feature files.
func featureSetup(t *testing.T, skill string, features map[string]string, prFiles ...string) *renderSetup {
	t.Helper()
	return featureSetupAfter(t, readyBody, skill, features, prFiles...)
}

// featureSetupAfter is featureSetup whose review posts the comment body after.
func featureSetupAfter(t *testing.T, after, skill string, features map[string]string, prFiles ...string) *renderSetup {
	t.Helper()
	r := newRenderSetup(t, nil, []forge.Comment{comment(9, after)})
	r.s.cfg.Render = nil
	r.parents = true
	r.s.cfg.VerifySkill = skill
	r.f.prFiles = prFiles
	r.onAdd = func() {
		dir := filepath.Join(r.wt, featureDir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			panic(err)
		}
		for name, body := range features {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				panic(err)
			}
		}
	}
	return r
}

func featurePrompt(t *testing.T, r *renderSetup) string {
	t.Helper()
	r.script(testutil.Reply{Stdout: okJSON})
	if _, err := r.review(); err != nil {
		t.Fatalf("Review: %v", err)
	}
	r.rr.Done()
	return promptOf(t, r.rr, 0)
}

// TestReviewFeatureMapVF41 covers SCENARIOS VF-41: fanind lists the features touched without a feature-file update.
func TestReviewFeatureMapVF41(t *testing.T) {
	t.Run("VF-41_touched_without_update_is_in_the_prompt", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{uiName: uiFeature}, "internal/ui/page.go")
		p := featurePrompt(t, r)
		for _, want := range []string{review.FeatureMapHeader, "- ui (" + featureDir + "/" + uiName + ")", "minor finding",
			"clearly internal"} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt lacks %q:\n%s", want, p)
			}
		}
	})
	t.Run("VF-41_a_feature_file_in_the_diff_adds_nothing", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{uiName: uiFeature}, "internal/ui/page.go",
			featureDir+"/"+uiName)
		if p := featurePrompt(t, r); strings.Contains(p, review.FeatureMapHeader) {
			t.Errorf("prompt has the feature map section although the map changed:\n%s", p)
		}
	})
	t.Run("VF-41_a_diff_outside_every_feature_adds_nothing", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{uiName: uiFeature}, "internal/other/x.go")
		if p := featurePrompt(t, r); strings.Contains(p, review.FeatureMapHeader) {
			t.Errorf("prompt has the feature map section for an unmapped diff:\n%s", p)
		}
	})
}

// TestReviewFeatureMapWithoutVerifyVF42 covers SCENARIOS VF-42: a project without verify_run gets today's prompt.
func TestReviewFeatureMapWithoutVerifyVF42(t *testing.T) {
	t.Run("VF-42_no_verify_run_no_feature_map_in_the_prompt", func(t *testing.T) {
		r := featureSetup(t, "", map[string]string{uiName: uiFeature}, "internal/ui/page.go")
		p := featurePrompt(t, r)
		if strings.Contains(p, review.FeatureMapHeader) || strings.Contains(p, "feature") {
			t.Errorf("prompt mentions the feature map:\n%s", p)
		}
	})
}

// TestReviewFeatureMapFailuresVF43 covers SCENARIOS VF-43: an unreadable feature map is an error, never an empty list.
func TestReviewFeatureMapFailuresVF43(t *testing.T) {
	tests := []struct {
		name     string
		features map[string]string
		skill    string
		want     error
	}{
		{"missing_features_dir", nil, "verify-other", featuremap.ErrUnreadable},
		{"invalid_frontmatter", map[string]string{uiName: "no frontmatter\n"}, verifySkill, featuremap.ErrInvalid},
		{"duplicate_name", map[string]string{"a.md": uiFeature, "b.md": uiFeature}, verifySkill, featuremap.ErrDuplicate},
	}
	for _, tt := range tests {
		t.Run("VF-43_"+tt.name+"_posts_nothing", func(t *testing.T) {
			r := featureSetup(t, tt.skill, tt.features, "internal/ui/page.go")
			r.script()
			_, err := r.review()
			if !errors.Is(err, review.ErrEvidence) || !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want ErrEvidence wrapping %v", err, tt.want)
			}
			r.rr.Done()
			if st := r.f.posted(); len(st) != 0 {
				t.Errorf("statuses = %+v, want none", st)
			}
		})
	}
	t.Run("VF-43_unreadable_file_list_posts_nothing", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{uiName: uiFeature})
		r.f.filesErr = forge.ErrUnreadable
		r.script()
		if _, err := r.review(); !errors.Is(err, forge.ErrUnreadable) {
			t.Fatalf("err = %v, want forge.ErrUnreadable", err)
		}
	})
	t.Run("VF-43_an_invalid_map_changed_by_the_PR_with_an_unreadable_file_list_posts_nothing", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{uiName: tooManyPaths()})
		r.f.filesErr = forge.ErrUnreadable
		r.script()
		_, err := r.review()
		if !errors.Is(err, review.ErrEvidence) || !errors.Is(err, featuremap.ErrInvalid) ||
			!errors.Is(err, forge.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrEvidence wrapping featuremap.ErrInvalid and forge.ErrUnreadable", err)
		}
		r.rr.Done()
		if st := r.f.posted(); len(st) != 0 || len(r.f.blockerComments) != 0 {
			t.Errorf("statuses = %+v, comments = %q, want none", st, r.f.blockerComments)
		}
	})
}

// tooManyPaths is a feature file with two more paths entries than pathglob allows.
func tooManyPaths() string { return manyPaths("ui") }

// manyPaths is tooManyPaths whose entries lie below internal/<pkg>.
func manyPaths(pkg string) string {
	var b strings.Builder
	b.WriteString("---\nname: ui\npaths:\n")
	for i := range pathglob.MaxPaths + 2 {
		fmt.Fprintf(&b, "  - internal/%s%d/**\n", pkg, i)
	}
	b.WriteString("---\nDrive the UI.\n")
	return b.String()
}

// fmBlockerBody is a not-ready review that lists fanind's feature map blocker id open itself, without a rule quote.
func fmBlockerBody(id string) string {
	return "## PR quality review\n\n- The feature map is invalid.\n\n```fanin-findings\n[]\n```\n\n" +
		"```fanin-blockers\n[{\"id\":\"" + id + "\",\"class\":\"must-fix\",\"impact\":\"wrong-behaviour\"," +
		"\"summary\":\"feature map invalid\",\"evidence\":\"ui.md\",\"acceptance\":\"it loads\",\"status\":\"open\"}]\n```\n\n" +
		"Merge readiness: Not ready"
}

// fmBlocker is fanind's blocker for the feature files features of featureDir, changed by a PR with the files changed.
func fmBlocker(t *testing.T, features map[string]string, changed []string) model.Blocker {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, body := range features {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	_, err := featuremap.Load(fsys, featureDir)
	if err == nil {
		t.Fatalf("feature files %v load, want an invalid map", features)
	}
	digest, derr := review.FeatureMapDigest(fsys)
	if derr != nil {
		t.Fatal(derr)
	}
	return review.FeatureMapBlocker(featureDir, changed, err, digest)
}

// reviewedBlocker is fanind's own blocker of a ready review of a PR with the files changed on the feature files
// features.
func reviewedBlocker(t *testing.T, features map[string]string, changed []string) model.Blocker {
	t.Helper()
	r := featureSetup(t, verifySkill, features, changed...)
	r.script(testutil.Reply{Stdout: okJSON})
	got, err := r.review()
	if err != nil {
		t.Fatalf("Review of %v: %v, want a not-ready verdict", features, err)
	}
	r.rr.Done()
	if len(got.Own) != 1 {
		t.Fatalf("own blockers of %v = %+v, want the feature map blocker", features, got.Own)
	}
	return got.Own[0]
}

// TestReviewInvalidFeatureMapVF67 covers SCENARIOS VF-67: an invalid feature map the PR changes is fanind's own
// must-fix blocker on a not-ready verdict, never a failed review.
func TestReviewInvalidFeatureMapVF67(t *testing.T) {
	file := featureDir + "/" + uiName
	changed := []string{"internal/ui/page.go", file}
	fm := fmBlocker(t, map[string]string{uiName: tooManyPaths()}, []string{file})
	tests := []struct {
		name     string
		features map[string]string
		want     []string
	}{
		{"too_many_paths", map[string]string{uiName: tooManyPaths()},
			[]string{file, "22 entries", fmt.Sprintf("at most %d", pathglob.MaxPaths)}},
		{"duplicate_name", map[string]string{uiName: uiFeature, "b.md": uiFeature}, []string{"duplicate", file}},
	}
	for _, tt := range tests {
		t.Run("VF-67_"+tt.name+"_is_not_ready_with_the_blocker_although_the_review_is_ready", func(t *testing.T) {
			r := featureSetup(t, verifySkill, tt.features, changed...)
			r.script(testutil.Reply{Stdout: okJSON})
			got, err := r.review()
			if err != nil {
				t.Fatalf("Review: %v, want a not-ready verdict", err)
			}
			r.rr.Done()
			if got.Verdict != review.NotReady {
				t.Errorf("verdict = %q, want %q", got.Verdict, review.NotReady)
			}
			want := fmBlocker(t, tt.features, []string{file})
			if len(got.Blockers) != 1 || got.Blockers[0].Class != model.BlockerMustFix || !got.Blockers[0].Open() ||
				!strings.HasPrefix(want.ID, review.FeatureMapBlockerPrefix) || want.RuleQuote == "" {
				t.Fatalf("blockers = %+v, want one open must-fix with a rule quote", got.Blockers)
			}
			if diff := cmp.Diff(want, got.Blockers[0]); diff != "" {
				t.Errorf("blocker (-want +got):\n%s", diff)
			}
			for _, w := range tt.want {
				if !strings.Contains(got.Blockers[0].Summary, w) {
					t.Errorf("summary = %q, want %q", got.Blockers[0].Summary, w)
				}
			}
			if len(got.Own) != 1 || got.Own[0].ID != want.ID {
				t.Errorf("own = %+v, want the feature map blocker as fanind's own", got.Own)
			}
			if p := promptOf(t, r.rr, 0); !strings.Contains(p, review.FeatureMapInvalidHeader) ||
				!strings.Contains(p, "`"+want.ID+"`") || strings.Contains(p, review.FeatureMapHeader) {
				t.Errorf("prompt lacks the invalid map section or has the upkeep list:\n%s", p)
			}
			if len(r.f.blockerComments) != 1 || !strings.Contains(r.f.blockerComments[0], want.ID) ||
				!strings.Contains(r.f.blockerComments[0], "Merge readiness: Not ready") {
				t.Errorf("follow-up comments = %q, want one naming the blocker", r.f.blockerComments)
			}
			if !strings.Contains(got.Text, want.ID) {
				t.Errorf("text = %q, want the blocker", got.Text)
			}
			res := headGate(t, r.f)
			if res.Verdict != gate.Red || !strings.Contains(res.String(), "feature map") {
				t.Errorf("gate = %s, want RED naming the feature map", res)
			}
		})
	}
	t.Run("VF-67_the_reviewers_own_blockers_stay", func(t *testing.T) {
		r := featureSetupAfter(t, notReadyBody, verifySkill, map[string]string{uiName: tooManyPaths()}, changed...)
		r.s.texts = review.Texts(t.TempDir())
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		r.rr.Done()
		var ids []string
		for _, b := range got.Blockers {
			ids = append(ids, b.ID)
		}
		if diff := cmp.Diff([]string{"B1", fm.ID}, ids); diff != "" {
			t.Errorf("blocker ids (-want +got):\n%s", diff)
		}
		if len(r.f.blockerComments) != 1 {
			t.Fatalf("follow-up comments = %d, want 1", len(r.f.blockerComments))
		}
		nudge, err := r.s.texts.Latest(project, number)
		if err != nil {
			t.Fatalf("Latest: %v", err)
		}
		for _, want := range []string{"`B1`", fm.ID, file} {
			if !strings.Contains(nudge, want) {
				t.Errorf("nudge text lacks %q:\n%s", want, nudge)
			}
		}
	})
	t.Run("VF-67_fanind_replaces_the_reviewers_entry_of_the_blocker", func(t *testing.T) {
		r := featureSetupAfter(t, fmBlockerBody(fm.ID), verifySkill, map[string]string{uiName: tooManyPaths()}, changed...)
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		r.rr.Done()
		if len(got.Blockers) != 1 || len(got.Own) != 1 || len(r.f.blockerComments) != 1 {
			t.Fatalf("blockers = %+v, own = %+v, comments = %q; want fanind's one blocker and its follow-up",
				got.Blockers, got.Own, r.f.blockerComments)
		}
		if diff := cmp.Diff(fm, got.Blockers[0]); diff != "" {
			t.Errorf("blocker (-want +got):\n%s", diff)
		}
	})
	t.Run("VF-67_fanind's_blocker_first_raised_in_a_later_round_stays_must-fix", func(t *testing.T) {
		for name, after := range map[string]string{"ready_review": readyBody, "reviewer_entry": fmBlockerBody(fm.ID)} {
			r := featureSetupAfter(t, after, verifySkill, map[string]string{uiName: tooManyPaths()}, changed...)
			r.script(testutil.Reply{Stdout: okJSON})
			got, err := r.review()
			if err != nil {
				t.Fatalf("%s: Review: %v", name, err)
			}
			r.rr.Done()
			out := ledger.Apply(nil, model.BlockerProgress{Rounds: 1}, got.Blockers)
			if len(out.Demoted) != 0 || len(out.Ledger) != 1 || out.Ledger[0].Class != model.BlockerMustFix ||
				!out.Ledger[0].Open() {
				t.Errorf("%s: round 2 ledger = %+v, demoted %v; want fanind's open must-fix", name, out.Ledger, out.Demoted)
			}
		}
	})
	t.Run("VF-67_an_acceptance_does_not_cover_a_different_invalid_map", func(t *testing.T) {
		dup := fmBlocker(t, map[string]string{uiName: uiFeature, "b.md": uiFeature}, []string{file})
		if again := fmBlocker(t, map[string]string{uiName: tooManyPaths()}, []string{file}); again.ID != fm.ID {
			t.Errorf("same map, ids %q and %q, want one", fm.ID, again.ID)
		}
		if dup.ID == fm.ID {
			t.Fatalf("two different invalid maps share the id %q", fm.ID)
		}
		accepted := fm
		accepted.Status = model.BlockerAccepted
		out := ledger.Apply([]model.Blocker{accepted}, model.BlockerProgress{Rounds: 1}, []model.Blocker{dup})
		if len(out.Ledger) != 2 || out.Ledger[1].ID != dup.ID || out.Ledger[1].Class != model.BlockerMustFix ||
			!out.Ledger[1].Open() {
			t.Errorf("ledger = %+v, want the new map's open must-fix beside the accepted one", out.Ledger)
		}
	})
	t.Run("VF-67_an_acceptance_does_not_cover_a_later_map_with_the_same_load_error", func(t *testing.T) {
		accepted := reviewedBlocker(t, map[string]string{uiName: tooManyPaths()}, changed)
		accepted.Status = model.BlockerAccepted
		for name, later := range map[string]map[string]string{
			"plus_a_broken_zz.md":       {uiName: tooManyPaths(), "zz.md": "Drive nothing.\n"},
			"22_other_entries":          {uiName: manyPaths("web")},
			"same_length_other_content": {uiName: manyPaths("db")},
		} {
			if name == "same_length_other_content" && len(later[uiName]) != len(tooManyPaths()) {
				t.Fatalf("%s: lengths %d and %d, want equal", name, len(later[uiName]), len(tooManyPaths()))
			}
			got := reviewedBlocker(t, later, changed)
			if got.ID == accepted.ID {
				t.Errorf("%s: id %q, want a new id for a different map", name, got.ID)
			}
			out := ledger.Apply([]model.Blocker{accepted}, model.BlockerProgress{Rounds: 2}, []model.Blocker{got})
			if len(out.Ledger) != 2 || out.Ledger[1].Class != model.BlockerMustFix || !out.Ledger[1].Open() {
				t.Errorf("%s: ledger = %+v, want the later map's open must-fix beside the accepted one", name, out.Ledger)
			}
		}
	})
	t.Run("VF-67_with_an_undocumented_decision_both_fanind_blockers_reach_the_worker", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{uiName: tooManyPaths()}, changed...)
		r.f.pr.Body = decisionBody
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		r.rr.Done()
		var ids []string
		for _, b := range got.Own {
			ids = append(ids, b.ID)
		}
		if diff := cmp.Diff([]string{model.BlockerDecisionSpec, fm.ID}, ids); diff != "" {
			t.Errorf("own blocker ids (-want +got):\n%s", diff)
		}
		if len(r.f.blockerComments) != 1 {
			t.Fatalf("follow-up comments = %d, want 1", len(r.f.blockerComments))
		}
		for _, want := range []string{model.BlockerDecisionSpec, fm.ID, decisionItem} {
			if !strings.Contains(r.f.blockerComments[0], want) {
				t.Errorf("follow-up comment lacks %q:\n%s", want, r.f.blockerComments[0])
			}
		}
		st := r.f.posted()
		if len(st) != 1 || !strings.Contains(st[0].Description, "decisions without a spec change") ||
			len([]rune(st[0].Description)) > review.DescriptionLimit {
			t.Errorf("statuses = %+v, want one naming the first blocker within the limit", st)
		}
	})
	// heldMap is a review of the PR with the invalid map whose first call posts the marked comment without a findings
	// block and whose second call fails as second says; it ends held.
	heldMap := func(t *testing.T, marked, second string) (review.Result, error) {
		t.Helper()
		again := []forge.Comment{comment(9, marked)}
		reply := testutil.Reply{Stdout: okJSON}
		switch second {
		case heldAgain:
			again = []forge.Comment{comment(9, marked+"\n")}
		case heldTimeout:
			reply = testutil.Reply{Err: runtime.ErrTimeout}
		}
		r := newRenderSetup(t, nil, []forge.Comment{comment(9, marked)}, again)
		r.s.cfg.Render = nil
		r.parents = true
		r.s.cfg.VerifySkill = verifySkill
		r.f.prFiles = changed
		r.onAdd = func() {
			dir := filepath.Join(r.wt, featureDir)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				panic(err)
			}
			if err := os.WriteFile(filepath.Join(dir, uiName), []byte(tooManyPaths()), 0o644); err != nil {
				panic(err)
			}
		}
		r.script(testutil.Reply{Stdout: okJSON}, reply)
		req := request()
		req.Dir = r.dir
		accepted := fm
		accepted.Status = model.BlockerAccepted
		req.Ledger = []model.Blocker{accepted}
		got, err := r.s.reviewer().Review(context.Background(), req)
		r.rr.Done()
		return got, err
	}
	for _, class := range []model.BlockerClass{model.BlockerMustFix, model.BlockerCritical} {
		for _, second := range []string{heldAgain, heldTimeout, "no_comment"} {
			t.Run(fmt.Sprintf("VF-67_an_accepted_map_blocker_does_not_cover_a_held_review_%s_%s", class, second),
				func(t *testing.T) {
					entry := strings.Replace(strings.Replace(mustFixJSON, `"B1"`, `"`+fm.ID+`"`, 1), `"must-fix"`,
						`"`+string(class)+`"`, 1)
					marked := "## PR quality review\n\n- the map.\n\n" + blockerBlock("["+entry+"]") +
						"\n\nMerge readiness: Not ready"
					got, err := heldMap(t, marked, second)
					if err != nil || got.Verdict != review.NotReady || !got.Held {
						t.Fatalf("Review = %+v, %v; want held not ready", got, err)
					}
					accepted := fm
					accepted.Status = model.BlockerAccepted
					out := ledger.Apply([]model.Blocker{accepted}, model.BlockerProgress{Rounds: 1}, got.Blockers)
					if !openAtLeast(out.Ledger, class) {
						t.Errorf("ledger = %+v, want an open %s: the acceptance covers no held review", out.Ledger, class)
					}
					if len(got.Own) != 1 || !got.Own[0].Open() || got.Own[0].ID == fm.ID {
						t.Errorf("own = %+v, want fanind's open blocker under an ID of its own", got.Own)
					}
				})
		}
	}
	t.Run("VF-67_a_held_review_keeps_faninds_blocker", func(t *testing.T) {
		owner := strings.Replace(mustFixJSON, `"must-fix"`, `"owner-decision"`, 1)
		marked := "## PR quality review\n\n- needs the owner.\n\n" + blockerBlock("["+owner+"]") +
			"\n\nMerge readiness: Not ready"
		r := newRenderSetup(t, nil, []forge.Comment{comment(9, marked)}, []forge.Comment{comment(9, marked)})
		r.s.cfg.Render = nil
		r.parents = true
		r.s.cfg.VerifySkill = verifySkill
		r.f.prFiles = changed
		r.onAdd = func() {
			dir := filepath.Join(r.wt, featureDir)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				panic(err)
			}
			if err := os.WriteFile(filepath.Join(dir, uiName), []byte(tooManyPaths()), 0o644); err != nil {
				panic(err)
			}
		}
		r.script(testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.NotReady || !got.Held {
			t.Fatalf("Review = %+v, %v; want held not ready", got, err)
		}
		r.rr.Done()
		if i := slices.IndexFunc(got.Blockers, func(b model.Blocker) bool { return b.ID == fm.ID }); i < 0 ||
			got.Blockers[i].Class != model.BlockerMustFix || !got.Blockers[i].Open() {
			t.Errorf("blockers = %+v, want fanind's open must-fix %s", got.Blockers, fm.ID)
		}
		if len(got.Own) != 1 || got.Own[0].ID != fm.ID {
			t.Errorf("own = %+v, want the feature map blocker", got.Own)
		}
	})
	t.Run("VF-67_a_valid_map_the_PR_changes_gets_no_blocker", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{uiName: uiFeature}, changed...)
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.Ready || got.Own != nil || len(r.f.blockerComments) != 0 {
			t.Errorf("Review = %+v, %v, comments %q; want ready without fanind's blocker", got, err, r.f.blockerComments)
		}
	})
}
