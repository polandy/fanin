package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	swWipA1 = "wip/a1"
	swWipM1 = "wip/m1"
)

// fakeWipForge records each branch delete; open are the heads of open PRs, gone the branches the forge lacks.
type fakeWipForge struct {
	mu      sync.Mutex
	open    []string
	gone    map[string]bool
	err     error
	openErr error
	deleted []string
}

func (f *fakeWipForge) OpenHeads(context.Context, config.Project) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.open), f.openErr
}

func (f *fakeWipForge) DeleteBranch(_ context.Context, _ config.Project, branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if f.gone[branch] {
		return forge.ErrNotFound
	}
	f.deleted = append(f.deleted, branch)
	return nil
}

func (f *fakeWipForge) deletes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deleted)
}

func (f *fakeWipForge) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// wipRun adds a run of task id in state.
func (h *harness) wipRun(id model.TaskID, state model.RunState) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: RunID(id, 1), TaskID: id, Number: 1, State: state, Token: "t"})
	})
}

func TestSweepWipBranch(t *testing.T) {
	// marker is a done task whose branch the sweep always deletes: the positive signal beside an absence.
	marker := func(h *harness) {
		h.addTask(model.Task{ID: "m1", State: model.TaskDone})
	}
	newWip := func(t *testing.T) (*harness, *fakeWipForge) {
		h := newHarness(t, testConfig())
		f := &fakeWipForge{}
		h.wipForge = f
		return h, f
	}

	t.Run("SW-21_a_canceled_task_loses_its_wip_branch_and_the_event_names_it", func(t *testing.T) {
		h, f := newWip(t)
		f.open = []string{"wip/a2"}
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		h.addTask(model.Task{ID: "a2", State: model.TaskCanceled}) // kept by its open PR: one scan each pass
		h.wipRun("a1", model.RunCanceled)
		h.start()
		if diff := cmp.Diff([]string{swWipA1}, f.deletes()); diff != "" {
			t.Errorf("deleted (-want +got):\n%s", diff)
		}
		if ev := h.events("a1", model.EventWipBranchDeleted); len(ev) != 1 {
			t.Errorf("wip_branch_deleted events = %q, want one", ev)
		}
		h.reapPass()
		if got := len(f.deletes()); got != 1 {
			t.Errorf("deletes after a second pass = %d, want 1", got)
		}
	})

	t.Run("SW-21_a_superseded_task_loses_its_wip_branch", func(t *testing.T) {
		h, f := newWip(t)
		h.addTask(model.Task{ID: "a1", State: model.TaskFailed})
		h.addTask(model.Task{ID: "a2", State: model.TaskQueued, After: nil})
		h.sql(`UPDATE tasks SET state = 'canceled', superseded_by = 'a2' WHERE id = 'a1'`)
		h.start()
		if diff := cmp.Diff([]string{swWipA1}, f.deletes()); diff != "" {
			t.Errorf("deleted (-want +got):\n%s", diff)
		}
	})

	t.Run("SW-21_a_branch_an_open_task_continues_stays", func(t *testing.T) {
		h, f := newWip(t)
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		h.addTask(model.Task{ID: "a2", State: model.TaskQueued, Branch: swWipA1})
		marker(h)
		h.start()
		if diff := cmp.Diff([]string{swWipM1}, f.deletes()); diff != "" {
			t.Errorf("deleted (-want +got):\n%s", diff)
		}
	})

	t.Run("SW-21_an_open_pr_on_the_branch_keeps_it", func(t *testing.T) {
		h, f := newWip(t)
		f.open = []string{swWipA1}
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		marker(h)
		h.start()
		h.reapPass()
		if diff := cmp.Diff([]string{swWipM1}, f.deletes()); diff != "" {
			t.Errorf("deleted (-want +got):\n%s", diff)
		}
		if ev := h.events("a1", model.EventWipBranchDeleted); len(ev) != 0 {
			t.Errorf("wip_branch_deleted events = %q, want none", ev)
		}
	})

	t.Run("SW-21_a_live_run_keeps_the_branch", func(t *testing.T) {
		h, f := newWip(t)
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		h.wipRun("a1", model.RunWorking)
		marker(h)
		h.start()
		if diff := cmp.Diff([]string{swWipM1}, f.deletes()); diff != "" {
			t.Errorf("deleted (-want +got):\n%s", diff)
		}
	})

	t.Run("SW-21_a_failed_delete_is_one_event_and_the_next_pass_retries", func(t *testing.T) {
		h, f := newWip(t)
		f.setErr(fmt.Errorf("forge: %w", errors.New("503")))
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		h.start()
		h.reapPass()
		h.reapPass()
		if kept := h.events("a1", model.EventResourceKept); len(kept) != 1 {
			t.Errorf("resource_kept events = %q, want one for the repeated error", kept)
		}
		if got := f.deletes(); len(got) != 0 {
			t.Errorf("deleted = %v, want none while the forge fails", got)
		}
		f.setErr(nil)
		h.reapPass()
		if diff := cmp.Diff([]string{swWipA1}, f.deletes()); diff != "" {
			t.Errorf("deleted after the forge recovered (-want +got):\n%s", diff)
		}
		if ev := h.events("a1", model.EventWipBranchDeleted); len(ev) != 1 {
			t.Errorf("wip_branch_deleted events = %q, want one", ev)
		}
	})

	t.Run("SW-21_a_branch_the_forge_lacks_records_nothing", func(t *testing.T) {
		h, f := newWip(t)
		f.gone = map[string]bool{swWipA1: true}
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		marker(h)
		h.start()
		if diff := cmp.Diff([]string{swWipM1}, f.deletes()); diff != "" {
			t.Errorf("deleted (-want +got):\n%s", diff)
		}
		for _, typ := range []model.EventType{model.EventWipBranchDeleted, model.EventResourceKept} {
			if ev := h.events("a1", typ); len(ev) != 0 {
				t.Errorf("%s events = %q, want none", typ, ev)
			}
		}
	})

	t.Run("SW-21_an_unreadable_pr_list_keeps_every_branch", func(t *testing.T) {
		h, f := newWip(t)
		f.openErr = errors.New("503")
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		h.start()
		h.reapPass()
		if got := f.deletes(); len(got) != 0 {
			t.Errorf("deleted = %v, want none while the open PRs are unreadable", got)
		}
	})
}
