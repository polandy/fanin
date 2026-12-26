package faninmcp

import (
	"strings"
	"testing"
)

// see SCENARIOS SC-57
func TestSC57NoteReachesTheWorker(t *testing.T) {
	const note = "outside allowed_paths: README.md"
	verify := VerifyResult{Outcome: OutcomePass, Passed: []string{"lint"}, Note: note}
	if got := verify.Text(); got != "verify pass: lint\n"+note {
		t.Errorf("verify text = %q, want the pass, then the note", got)
	}
	if got := (PushAnswer{Pushed: "abc", PR: 7, Note: note}).Text(); !strings.HasSuffix(got, "\n"+note) {
		t.Errorf("push text = %q, want it to end with the note", got)
	}
	out := HookAnswer{Context: note}.Output(HookGuard).Specific
	if out.HookEventName != HookNamePreTool || out.AdditionalContext != note || out.PermissionDecision != "" {
		t.Errorf("guard output = %+v, want the note as context and no decision", out)
	}
	if got := (HookAnswer{}).Output(HookGuard); got != (HookSpecificOutput{}) {
		t.Errorf("guard output without a note = %+v, want none", got)
	}
}
