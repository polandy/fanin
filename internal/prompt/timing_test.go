package prompt_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/prompt"
)

// see SCENARIOS QL-40
func TestQL40TimingRule(t *testing.T) {
	for _, want := range []string{"never fixed by a longer timeout", "test.slow()", "completion signal",
		"injected clock", prompt.RootCauseLabel} {
		if rule := prompt.TimingRule; !strings.Contains(rule, want) {
			t.Errorf("TimingRule lacks %q: %s", want, rule)
		}
	}
	t.Run("QL-40_the_fix_nudge_carries_it", func(t *testing.T) {
		got, err := prompt.Render(prompt.NudgeFix, prompt.Vars{Hint: "RED: ci"})
		if err != nil || !strings.Contains(got, prompt.TimingRule) {
			t.Errorf("Render(nudge-fix) = %q, %v; want the timing rule", got, err)
		}
	})
}
