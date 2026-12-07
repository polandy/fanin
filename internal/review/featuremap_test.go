package review_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	verifySkill = "verify-web"
	featureDir  = ".claude/skills/verify-web/features"
	uiFeature   = "---\nname: ui\npaths:\n  - internal/ui/**\n---\nDrive the UI.\n"
)

// featureSetup is a render setup without render checks whose worktree checkout holds the given feature files.
func featureSetup(t *testing.T, skill string, features map[string]string, prFiles ...string) *renderSetup {
	t.Helper()
	r := newRenderSetup(t, nil, []forge.Comment{comment(9, readyBody)})
	r.s.cfg.Render = nil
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

// scriptNoRender queues the calls of a review without a render check, which asks for the head's parents.
func (r *renderSetup) scriptNoRender(claude ...testutil.Reply) {
	r.rr.Expect([]string{gitBin, "-C", r.dir, gitFetch, "-q", gitRemote, headBranch}, testutil.Reply{})
	r.rr.Expect([]string{gitBin, "-C", r.dir, "rev-list", "--parents", "-n", "1", headSHA}, ownCommit)
	r.rr.Expect([]string{gitBin, "-C", r.dir, gitWorktree, "add", "-q", "--detach", r.wt, headSHA}, testutil.Reply{})
	for _, c := range claude {
		r.rr.Expect(claudeArgv, c)
	}
	r.rr.Expect([]string{gitBin, "-C", r.dir, gitWorktree, gitRemove, "--force", r.wt}, testutil.Reply{})
}

func featurePrompt(t *testing.T, r *renderSetup) string {
	t.Helper()
	r.scriptNoRender(testutil.Reply{Stdout: okJSON})
	if _, err := r.review(); err != nil {
		t.Fatalf("Review: %v", err)
	}
	r.rr.Done()
	return promptOf(t, r.rr, 0)
}

// TestReviewFeatureMapVF41 covers SCENARIOS VF-41: fanind lists the features touched without a feature-file update.
func TestReviewFeatureMapVF41(t *testing.T) {
	t.Run("VF-41_touched_without_update_is_in_the_prompt", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{"ui.md": uiFeature}, "internal/ui/page.go")
		p := featurePrompt(t, r)
		for _, want := range []string{review.FeatureMapHeader, "- ui (" + featureDir + "/ui.md)", "not ready",
			"clearly internal"} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt lacks %q:\n%s", want, p)
			}
		}
	})
	t.Run("VF-41_a_feature_file_in_the_diff_adds_nothing", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{"ui.md": uiFeature}, "internal/ui/page.go",
			featureDir+"/ui.md")
		if p := featurePrompt(t, r); strings.Contains(p, review.FeatureMapHeader) {
			t.Errorf("prompt has the feature map section although the map changed:\n%s", p)
		}
	})
	t.Run("VF-41_a_diff_outside_every_feature_adds_nothing", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{"ui.md": uiFeature}, "internal/other/x.go")
		if p := featurePrompt(t, r); strings.Contains(p, review.FeatureMapHeader) {
			t.Errorf("prompt has the feature map section for an unmapped diff:\n%s", p)
		}
	})
}

// TestReviewFeatureMapWithoutVerifyVF42 covers SCENARIOS VF-42: a project without verify_run gets today's prompt.
func TestReviewFeatureMapWithoutVerifyVF42(t *testing.T) {
	r := featureSetup(t, "", map[string]string{"ui.md": uiFeature}, "internal/ui/page.go")
	p := featurePrompt(t, r)
	if strings.Contains(p, review.FeatureMapHeader) || strings.Contains(p, "feature") {
		t.Errorf("VF-42: prompt mentions the feature map:\n%s", p)
	}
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
		{"invalid_frontmatter", map[string]string{"ui.md": "no frontmatter\n"}, verifySkill, featuremap.ErrInvalid},
		{"duplicate_name", map[string]string{"a.md": uiFeature, "b.md": uiFeature}, verifySkill, featuremap.ErrDuplicate},
	}
	for _, tt := range tests {
		t.Run("VF-43_"+tt.name+"_posts_nothing", func(t *testing.T) {
			r := featureSetup(t, tt.skill, tt.features, "internal/ui/page.go")
			r.scriptNoRender()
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
		r := featureSetup(t, verifySkill, map[string]string{"ui.md": uiFeature})
		r.f.filesErr = forge.ErrUnreadable
		r.scriptNoRender()
		if _, err := r.review(); !errors.Is(err, forge.ErrUnreadable) {
			t.Fatalf("err = %v, want forge.ErrUnreadable", err)
		}
	})
}
