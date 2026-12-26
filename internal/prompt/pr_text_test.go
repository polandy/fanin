package prompt

import (
	"strings"
	"testing"
)

// TestRH46PromptsNameTheWayToCorrectThePRText: see SCENARIOS RH-46.
func TestRH46PromptsNameTheWayToCorrectThePRText(t *testing.T) {
	texts := map[string]string{}
	for _, w := range workerVariants {
		texts[w.name] = renderVariant(t, w)
	}
	for _, n := range []Name{NudgeFix, NudgeReview, NudgeHygiene} {
		texts[string(n)] = mustRender(t, n, Vars{Hint: testRedHint})
	}
	for name, text := range texts {
		for _, want := range []string{"`gh pr edit`", "`fanin_push`", "whole new `body`", "no new commit"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, text)
			}
		}
	}
}
