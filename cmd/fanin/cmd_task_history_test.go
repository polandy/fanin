package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestAC17TaskHistoryCommands: fanin task list --state and fanin task events page through every row once
// (SCENARIOS AC-17).
func TestAC17TaskHistoryCommands(t *testing.T) {
	st, clk, url := startDaemon(t)
	ctx := context.Background()
	const n = 7
	for i := range n {
		clk.Advance(time.Second)
		id := model.TaskID(fmt.Sprintf("d%d", i))
		if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Prompt: "done " + string(id),
				Shape: model.ShapePR}); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, id, model.TaskCanceled, "")
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("AC-17_task_list_state_pages_newest_first", func(t *testing.T) {
		code, out, errOut := taskRun(t, url, argTask, taskList, "--state", string(model.TaskCanceled), "--limit", "2")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if code != cli.ExitOK || len(lines) != n {
			t.Fatalf("exit %d, %d lines %q, stderr %q; want %d lines", code, len(lines), out, errOut, n)
		}
		for i, l := range lines {
			if want := fmt.Sprintf("d%d\t", n-1-i); !strings.HasPrefix(l, want) {
				t.Errorf("line %d = %q, want it to start with %q", i, l, want)
			}
		}
	})
	t.Run("AC-17_task_events_pages_oldest_first", func(t *testing.T) {
		all, err := st.Events(ctx, "d3")
		if err != nil || len(all) < 2 {
			t.Fatalf("events of d3: %d, %v", len(all), err)
		}
		code, out, errOut := taskRun(t, url, argTask, taskEvents, "d3", "--limit", "1")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if code != cli.ExitOK || len(lines) != len(all) {
			t.Fatalf("exit %d, out %q, stderr %q; want %d lines", code, out, errOut, len(all))
		}
		for i, ev := range all {
			if want := fmt.Sprintf("%d\t", ev.Seq); !strings.HasPrefix(lines[i], want) || !strings.Contains(lines[i], string(ev.Type)) {
				t.Errorf("line %d = %q, want seq %d and type %s", i, lines[i], ev.Seq, ev.Type)
			}
		}
	})
	t.Run("AC-17_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{
			{argTask, taskList, "--state", string(model.TaskQueued)},
			{argTask, taskList, "--limit", "5"},
			{argTask, taskList, "--state", string(model.TaskDone), "--limit", "0"},
			{argTask, taskEvents},
			{argTask, taskEvents, "a", "b"},
		} {
			if code, _, _ := taskRun(t, url, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want usage %d", args, code, cli.ExitUsage)
			}
		}
	})
	t.Run("AC-17_unknown_task", func(t *testing.T) {
		if code, _, errOut := taskRun(t, url, argTask, taskEvents, "nope"); code == cli.ExitOK || !strings.Contains(errOut, "nope") {
			t.Errorf("events of an unknown task: exit %d, stderr %q", code, errOut)
		}
	})
}
