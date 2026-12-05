package review_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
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
