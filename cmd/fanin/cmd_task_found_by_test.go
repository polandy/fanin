package main

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS SF-100, SF-101: --found-by stores who found the defect; an unknown value is a usage error.
func TestTaskAddFoundBy(t *testing.T) {
	t.Run("SF-100_a_task_added_with_found_by_acceptance_stores_it", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "fix it",
			"--found-by", "acceptance")
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 || ts[0].FoundBy != model.FoundByAcceptance {
			t.Errorf("exit %d, stderr %q, tasks %+v; want one task found by acceptance", code, errOut, ts)
		}
	})
	t.Run("SF-100_fix_for_without_found_by_stays_allowed", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		if code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask,
			"red pr"); code != cli.ExitOK {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		target := queued(t, st)[0].ID
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "fix",
			"--fix-for", string(target))
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 2 || ts[1].FoundBy != "" {
			t.Errorf("exit %d, stderr %q, tasks %+v; want a second task without found_by", code, errOut, ts)
		}
	})
	t.Run("SF-101_an_unknown_value_is_refused_and_the_message_lists_the_six", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "fix it",
			"--found-by", "qa")
		if code != cli.ExitUsage || len(queued(t, st)) != 0 {
			t.Fatalf("exit %d, stderr %q; want usage error 2 and nothing queued", code, errOut)
		}
		for _, v := range model.AllFoundBy {
			if !strings.Contains(errOut, string(v)) {
				t.Errorf("stderr %q does not name %s", errOut, v)
			}
		}
	})
}
