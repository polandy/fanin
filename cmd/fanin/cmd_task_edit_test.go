package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	editCLIText = "add the edit command to the CLI with tests for the queued and the started task"
	editCLIID   = "alpha-1"
)

// see SCENARIOS IN-7, IN-8, IN-10
func TestTaskEditCommand(t *testing.T) {
	add := func(t *testing.T, url string, args ...string) model.TaskID {
		t.Helper()
		code, out, errOut := taskRun(t, url, append([]string{argTask, "add", flagAccept, projectFlag, projAlpha, flagTask, editCLIText},
			args...)...)
		if code != cli.ExitOK {
			t.Fatalf("task add: exit %d, stderr %q", code, errOut)
		}
		return model.TaskID(strings.TrimSpace(out))
	}
	t.Run("IN-7_flags_change_only_their_fields", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		dep := add(t, url)
		id := add(t, url, "--after", string(dep))
		file := filepath.Join(t.TempDir(), "task.md")
		if err := os.WriteFile(file, []byte("fix it"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := taskRun(t, url, argTask, taskEdit, string(id), "--task-file", file, "--priority", "low",
			"--after", "")
		if code != cli.ExitOK || out != string(id)+": edited text, title, priority, after\nwarning: the text has 2 words; "+
			"a worker needs the goal, the behaviour and the tests, aim for 8 words or more\n" {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		got, err := st.Task(context.Background(), id)
		if err != nil || got.Prompt != "fix it" || got.Priority != model.PriorityLow || len(got.After) != 0 ||
			got.OwnerModel != "" {
			t.Errorf("task = %+v, %v; want the new text, low, no waits, the model kept", got, err)
		}
	})
	t.Run("IN-8_a_started_task_is_refused_naming_the_replacement", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		id := add(t, url)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: model.RunID(id + "-run-1"), TaskID: id, Number: 1})
		}); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := taskRun(t, url, argTask, taskEdit, string(id), flagTask, "new text")
		if code == cli.ExitOK || !strings.Contains(errOut, "--replacement") {
			t.Errorf("exit %d, stderr %q; want a failure naming --replacement", code, errOut)
		}
	})
	for name, args := range map[string][]string{
		"no_field":       {argTask, taskEdit, editCLIID},
		"no_task":        {argTask, taskEdit, "--title", "x"},
		"task_and_file":  {argTask, taskEdit, editCLIID, flagTask, "a", "--task-file", "f"},
		"missing_file":   {argTask, taskEdit, editCLIID, "--task-file", "/nonexistent/fanin-task.md"},
		"extra_argument": {argTask, taskEdit, editCLIID, "--title", "x", "y"},
	} {
		t.Run("usage_"+name, func(t *testing.T) {
			_, url := startIntakeDaemon(t)
			if code, _, errOut := taskRun(t, url, args...); code != cli.ExitUsage {
				t.Errorf("exit %d, stderr %q; want usage error", code, errOut)
			}
		})
	}
}
