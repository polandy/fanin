package sched

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// archiveTask is the finished task the archive pass tests move.
const archiveTask = model.TaskID("a1")

func (h *harness) live(id model.TaskID) bool {
	h.t.Helper()
	_, err := h.st.Task(h.t.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.t.Fatal(err)
	}
	return err == nil
}

// see SCENARIOS OB-40, OB-42
func TestArchivePass(t *testing.T) {
	parallel(t)
	window := model.DefaultArchiveAfter
	t.Run("OB-40_the_daily_pass_archives_a_finished_task_past_the_window", func(t *testing.T) {
		cfg := testConfig()
		cfg.ArchiveAfter = config.Duration(window)
		h := newHarness(t, cfg)
		h.cfg.Store = h.path
		h.finishedTask(archiveTask)
		h.start()
		h.until(h.logged(tasksArchived))
		if !h.live(archiveTask) {
			t.Fatal("task archived inside the window, want it kept")
		}
		h.advance(window + RetentionEvery)
		h.until(func() bool { return !h.live(archiveTask) })
		h.until(func() bool { return strings.Contains(h.logs.String(), " tasks=1 ") })
		if _, err := h.st.ArchivedTask(t.Context(), archiveTask, archive.Dir{Path: archive.DirOf(h.path)}); err != nil {
			t.Errorf("ArchivedTask = %v; want it readable from the archive", err)
		}
	})
	t.Run("OB-40_zero_or_no_store_path_turns_the_pass_off", func(t *testing.T) {
		for _, cfg := range []config.Config{testConfig(), func() config.Config {
			c := testConfig()
			c.ArchiveAfter = config.Duration(window)
			return c
		}()} {
			h := newHarness(t, cfg)
			h.finishedTask(archiveTask)
			h.start()
			h.advance(window + RetentionEvery)
			h.until(func() bool { return strings.Count(h.logs.String(), storageMaintained) >= 2 })
			if !h.live(archiveTask) || strings.Contains(h.logs.String(), tasksArchived) {
				t.Errorf("the pass archived or logged %q, want it off", tasksArchived)
			}
		}
	})
	t.Run("OB-42_a_failing_write_logs_keeps_the_task_and_runs_again", func(t *testing.T) {
		cfg := testConfig()
		cfg.ArchiveAfter = config.Duration(window)
		h := newHarness(t, cfg)
		h.cfg.Store = h.path
		h.finishedTask(archiveTask)
		dir := archive.DirOf(h.path)
		if err := os.WriteFile(dir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		h.start()
		h.advance(window + RetentionEvery)
		h.until(h.logged(archiveFailed))
		if !h.live(archiveTask) {
			t.Error("task gone after a failed archive write, want it kept")
		}
		if strings.Contains(h.logs.String(), stepFailed) {
			t.Errorf("logs carry %q: a failed archive pass is no step failure", stepFailed)
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		h.advance(RetentionRetry)
		h.until(func() bool { return !h.live(archiveTask) })
	})
}

// see SCENARIOS OB-40
func TestArchiveBatches(t *testing.T) {
	b := store.ArchiveBatch{Limit: 2}
	t.Run("OB-40_batches_run_until_one_is_not_full", func(t *testing.T) {
		answers := []store.Archived{{Tasks: 2, Files: 1}, {Tasks: 1, Changed: 1, Files: 2}, {Tasks: 1, Files: 1}}
		calls := 0
		total, batches, err := archiveBatches(t.Context(), b, func(context.Context, store.ArchiveBatch) (store.Archived, error) {
			calls++
			return answers[calls-1], nil
		})
		if want := (store.Archived{Tasks: 4, Changed: 1, Files: 4}); err != nil || batches != 3 || total != want {
			t.Errorf("archiveBatches = %+v, %d, %v; want %+v in three batches", total, batches, err, want)
		}
	})
	t.Run("OB-40_a_full_batch_of_changed_tasks_stops", func(t *testing.T) {
		_, batches, err := archiveBatches(t.Context(), b, func(context.Context, store.ArchiveBatch) (store.Archived, error) {
			return store.Archived{Changed: 2}, nil
		})
		if err != nil || batches != 1 {
			t.Errorf("archiveBatches = %d, %v; want one batch", batches, err)
		}
	})
	t.Run("OB-40_a_canceled_context_stops_between_batches", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		_, batches, err := archiveBatches(ctx, b, func(context.Context, store.ArchiveBatch) (store.Archived, error) {
			cancel()
			return store.Archived{Tasks: 2}, nil
		})
		if err == nil || batches != 1 {
			t.Errorf("archiveBatches after a cancel = %d, %v; want one batch and the context error", batches, err)
		}
	})
}
