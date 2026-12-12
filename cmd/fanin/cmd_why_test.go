package main

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
)

// TestWhyCommand prints the one sentence of GET /api/v1/tasks/{id}/why (SCENARIOS ST-7).
func TestWhyCommand(t *testing.T) {
	t.Run("ST-7_why_prints_the_sentence", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, "why", "a1")
		if code != cli.ExitOK || !strings.HasPrefix(out, "task a1 waits for the owner's answer to question ") ||
			strings.Count(out, "\n") != 1 {
			t.Errorf("exit %d, stdout %q, stderr %q; want the one owner-question sentence", code, out, errOut)
		}
	})
	t.Run("ST-7_unknown_task_is_an_error", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, "why", "nope")
		if code != cli.ExitError || out != "" || !strings.Contains(errOut, "404") {
			t.Errorf("exit %d, stdout %q, stderr %q; want an error naming the 404", code, out, errOut)
		}
	})
	t.Run("ST-7_why_needs_one_task", func(t *testing.T) {
		code, _, errOut := ownerRun(t, "http://127.0.0.1:1", "why")
		if code != cli.ExitUsage || !strings.Contains(errOut, "fanin why <task>") {
			t.Errorf("exit %d, stderr %q; want a usage error", code, errOut)
		}
	})
}
