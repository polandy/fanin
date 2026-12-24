package prompt_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// see SCENARIOS OC-73
func TestBlockingRuleOC73(t *testing.T) {
	blocking, minor, ok := strings.Cut(prompt.BlockingRule, "Everything else is minor")
	if !ok {
		t.Fatalf("OC-73: the rule does not say what is minor:\n%s", prompt.BlockingRule)
	}
	t.Run("OC-73_every_blocking_impact_is_a_kind_of_the_rule", func(t *testing.T) {
		for _, i := range model.AllBlockingImpacts {
			if n := strings.Count(blocking, "(`"+string(i)+"`)"); n != 1 {
				t.Errorf("the rule names %q %d times, want once:\n%s", i, n, blocking)
			}
		}
	})
	t.Run("OC-73_the_minor_findings_are_named_with_what_happens_to_them", func(t *testing.T) {
		for _, want := range []string{"style", "naming", "wording", "developer docs", "commit order", "more tests",
			"refactoring", "never makes the verdict Not ready", "never becomes a follow-up task", "dropped"} {
			if !strings.Contains(minor, want) {
				t.Errorf("the minor part lacks %q:\n%s", want, minor)
			}
		}
	})
	t.Run("OC-73_the_rule_wins_over_the_project_texts", func(t *testing.T) {
		for _, want := range []string{"wins", "review skill", "CLAUDE.md", "minor"} {
			if !strings.Contains(prompt.BlockingRuleWins, want) {
				t.Errorf("the precedence lacks %q: %s", want, prompt.BlockingRuleWins)
			}
		}
	})
	t.Run("OC-73_a_review_nudge_asks_for_the_blockers_and_the_minor_findings", func(t *testing.T) {
		got, err := prompt.Render(prompt.NudgeReview, prompt.Vars{Hint: "B1"})
		if err != nil || !strings.Contains(got, "every blocker") || !strings.Contains(got, "minor findings") {
			t.Errorf("Render(nudge-review) = %q, %v; want the blockers and the minor findings", got, err)
		}
	})
}
