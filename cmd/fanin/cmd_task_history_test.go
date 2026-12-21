package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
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
	t.Run("AC-17_task_events_newest_limit_oldest_first", func(t *testing.T) {
		all, err := st.Events(ctx, "d3")
		if err != nil || len(all) < 2 {
			t.Fatalf("events of d3: %d, %v", len(all), err)
		}
		for _, limit := range []int{1, len(all) - 1, len(all), len(all) + 5} {
			code, out, errOut := taskRun(t, url, argTask, taskEvents, "d3", "--limit", fmt.Sprint(limit))
			want := all[max(0, len(all)-limit):]
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if code != cli.ExitOK || len(lines) != len(want) {
				t.Fatalf("limit %d: exit %d, out %q, stderr %q; want %d lines", limit, code, out, errOut, len(want))
			}
			for i, ev := range want {
				if w := fmt.Sprintf("%d\t", ev.Seq); !strings.HasPrefix(lines[i], w) || !strings.Contains(lines[i], string(ev.Type)) {
					t.Errorf("limit %d line %d = %q, want seq %d and type %s", limit, i, lines[i], ev.Seq, ev.Type)
				}
			}
		}
	})
	t.Run("AC-17_task_events_default_limit", func(t *testing.T) {
		const extra = wire.ListPageSize + 20
		if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			for range extra {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: projAlpha, TaskID: "d3", Detail: "x"}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		all, err := st.Events(ctx, "d3")
		if err != nil || len(all) <= wire.ListPageSize {
			t.Fatalf("events of d3: %d, %v", len(all), err)
		}
		code, out, errOut := taskRun(t, url, argTask, taskEvents, "d3")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if code != cli.ExitOK || len(lines) != wire.ListPageSize {
			t.Fatalf("exit %d, %d lines, stderr %q; want %d", code, len(lines), errOut, wire.ListPageSize)
		}
		if w := fmt.Sprintf("%d\t", all[len(all)-1].Seq); !strings.HasPrefix(lines[len(lines)-1], w) {
			t.Errorf("last line = %q, want the newest event %s", lines[len(lines)-1], w)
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

// prunedTaskID is the task whose events TestOB39TaskEventsSaysPruned prunes.
const prunedTaskID = model.TaskID("pruned1")

// TestOB39TaskEventsSaysPruned: fanin task events prints a line for the events the retention pass pruned before the
// ones it lists (SCENARIOS OB-39).
func TestOB39TaskEventsSaysPruned(t *testing.T) {
	st, clk, url := startDaemon(t)
	ctx := context.Background()
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: prunedTaskID, Project: projAlpha, Prompt: "p", Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, prunedTaskID, model.TaskCanceled, "")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	clk.Advance(model.DefaultEventRetention + model.Day)
	got, err := st.PruneEvents(ctx, store.EventPrune{Before: clk.Now().Add(-model.DefaultEventRetention), Tasks: 1})
	if err != nil || got.Tasks != 1 {
		t.Fatalf("PruneEvents = %+v, %v; want the task pruned", got, err)
	}
	code, out, errOut := taskRun(t, url, argTask, taskEvents, string(prunedTaskID))
	if want := fmt.Sprintf("older events pruned: %d\n", got.TaskEvents); code != cli.ExitOK || out != want {
		t.Errorf("exit %d, out %q, stderr %q; want %q", code, out, errOut, want)
	}
}
