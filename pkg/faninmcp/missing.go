package faninmcp

import "strings"

// MissingDecisionsText names the decisions a PR description misses and how to fix it (SCENARIOS AW-66, AW-73).
func MissingDecisionsText(missing []string) string {
	return "name each under ## Decisions (self) with a spec document the PR changes or " +
		"\"no spec impact: <reason>\":\n- " + strings.Join(missing, "\n- ") +
		"\nedit the PR description with gh pr edit, or call " + ToolPush + " with your branch and the whole new body"
}
