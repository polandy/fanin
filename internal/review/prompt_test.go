package review_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// TestPromptRoutineRule covers SCENARIOS OA-45: a reviewer decides a routine choice and names the decision.
func TestPromptRoutineRule(t *testing.T) {
	p := review.Prompt("/pr-review", forge.PR{Number: 7, HeadSHA: "abc", HeadBranch: "feat/x", BaseBranch: "main"})
	for _, want := range []string{"Ask the owner nothing about a routine choice", faninmcp.NonRoutineText()} {
		if !strings.Contains(p, want) {
			t.Errorf("OA-45: prompt lacks %q:\n%s", want, p)
		}
	}
}

// TestPromptCarriesLiveDescription covers SCENARIOS OC-30: the prompt holds the PR title and body read at review time.
func TestPromptCarriesLiveDescription(t *testing.T) {
	pr := forge.PR{Number: 7, HeadSHA: "1234abc", HeadBranch: "feat/x", BaseBranch: "main", Title: "feat: live title",
		Body: "live body text"}
	p := review.Prompt("/pr-review", pr)
	for _, want := range []string{"feat: live title", "live body text", string(model.BlockerDescription)} {
		if !strings.Contains(p, want) {
			t.Errorf("OC-30: prompt lacks %q:\n%s", want, p)
		}
	}
}

// TestDescriptionFingerprint covers SCENARIOS OC-30: the fingerprint changes with the title or the body only.
func TestDescriptionFingerprint(t *testing.T) {
	base := forge.PR{Title: "t", Body: "b", HeadSHA: "1234abc"}
	same := base
	same.HeadSHA = "5678def"
	if review.Fingerprint(base) != review.Fingerprint(same) {
		t.Error("OC-30: a new head changed the description fingerprint")
	}
	for name, mod := range map[string]func(*forge.PR){"new title": func(p *forge.PR) { p.Title = "t2" },
		"new body": func(p *forge.PR) { p.Body = "b2" }} {
		changed := base
		mod(&changed)
		if review.Fingerprint(base) == review.Fingerprint(changed) {
			t.Errorf("OC-30: a new %s kept the description fingerprint", name)
		}
	}
}

// see SCENARIOS QL-40
func TestQL40PromptTimingRule(t *testing.T) {
	p := review.Prompt("/pr-review", forge.PR{Number: 7, HeadSHA: "abc", HeadBranch: "feat/x", BaseBranch: "main"})
	for _, want := range []string{prompt.TimingRule, review.TimingNotReady} {
		if !strings.Contains(p, want) {
			t.Errorf("QL-40: prompt lacks %q:\n%s", want, p)
		}
	}
}

// see SCENARIOS PH-20
func TestPH20PromptFilesNoNumberFollowUp(t *testing.T) {
	p := review.Prompt("/pr-review", forge.PR{Number: 7, HeadSHA: "abc", HeadBranch: "feat/x", BaseBranch: "main"})
	if !strings.Contains(p, review.NumbersNotFollowUp) {
		t.Errorf("PH-20: prompt lacks %q:\n%s", review.NumbersNotFollowUp, p)
	}
}
