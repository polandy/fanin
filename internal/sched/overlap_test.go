package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const changedFile = "internal/sched/dispatch.go"

// fakeChanges answers the head and changed files of every PR, or err, and counts the file reads.
type fakeChanges struct {
	head  string
	files []string
	err   error
	reads int
}

func (f *fakeChanges) PRView(context.Context, config.Project, int) (forge.PR, error) {
	return forge.PR{HeadSHA: f.head}, nil
}

func (f *fakeChanges) PRFiles(context.Context, config.Project, int) ([]string, error) {
	f.reads++
	return f.files, f.err
}

// overlapSetup returns a harness with one slot and room for PRs, where a1 holds an active PR 7.
func overlapSetup(t *testing.T, ch *fakeChanges) *harness {
	t.Helper()
	cfg := oneSlot()
	cfg.Projects[0].MaxActivePRs = 3
	h := newHarness(t, cfg)
	h.prs = ch
	h.addTask(ownerTask("a1"))
	h.start()
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunResult(ctx, RunID("a1", 1), model.Result{Kind: model.ResultDonePR, PR: 7})
	})
	h.until(h.taskIn("a1", model.TaskGating))
	return h
}

// addTogether creates the tasks in one transaction, a minute apart, so none starts before the others exist.
func (h *harness) addTogether(tasks ...model.Task) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, task := range tasks {
			task.Project, task.Shape = projAlpha, model.ShapePR
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
			h.clk.Advance(time.Minute)
		}
		return nil
	})
}

// startedAfter waits for n starts and returns the tasks in start order.
func (h *harness) startedAfter(n int) []model.TaskID {
	h.t.Helper()
	var ids []model.TaskID
	h.until(func() bool {
		h.rt.mu.Lock()
		defer h.rt.mu.Unlock()
		ids = ids[:0]
		for _, sp := range h.rt.specs {
			ids = append(ids, sp.TaskID)
		}
		return len(ids) >= n
	})
	return ids
}

func wantSecond(t *testing.T, ids []model.TaskID, want model.TaskID) {
	t.Helper()
	if ids[1] != want {
		t.Errorf("start order = %v, want %s right after a1", ids, want)
	}
}

func scoped(task model.Task, paths ...string) model.Task {
	task.AllowedPaths = paths
	return task
}

func TestOverlapRanking(t *testing.T) {
	t.Run("CH-25_an_overlapping_task_starts_after_a_disjoint_one", func(t *testing.T) {
		h := overlapSetup(t, &fakeChanges{files: []string{changedFile}})
		h.addTogether(scoped(ownerTask("b1"), "internal/sched/"), scoped(ownerTask("b2"), "docs/"))
		wantSecond(t, h.startedAfter(2), "b2")
	})

	t.Run("CH-25_the_sole_candidate_still_starts", func(t *testing.T) {
		h := overlapSetup(t, &fakeChanges{files: []string{changedFile}})
		h.addTask(scoped(ownerTask("b1"), "internal/sched/"))
		wantSecond(t, h.startedAfter(2), "b1")
	})

	t.Run("CH-25_a_fix_lane_task_is_not_ranked_behind", func(t *testing.T) {
		h := overlapSetup(t, &fakeChanges{files: []string{changedFile}})
		fix := scoped(ownerTask("f1"), "internal/sched/")
		fix.FixLane = true
		h.addTogether(fix, scoped(ownerTask("b2"), "docs/"))
		if ids := h.startedAfter(3); !slices.Contains(ids, "f1") {
			t.Errorf("start order = %v, want the fix lane task f1 started", ids)
		}
	})

	t.Run("CH-25_an_unreadable_answer_keeps_the_order_and_logs", func(t *testing.T) {
		h := overlapSetup(t, &fakeChanges{err: errors.New("forge down")})
		h.addTogether(scoped(ownerTask("b1"), "internal/sched/"), scoped(ownerTask("b2"), "docs/"))
		wantSecond(t, h.startedAfter(2), "b1")
		if !strings.Contains(h.logs.String(), "level=WARN") || !strings.Contains(h.logs.String(), "changed files") {
			t.Errorf("log = %q, want a warning about the unreadable changed files", h.logs.String())
		}
	})

	t.Run("CH-25_files_are_read_once_per_head", func(t *testing.T) {
		ch := &fakeChanges{head: "h1", files: []string{changedFile}}
		s := &Scheduler{d: Deps{PRs: ch}, changed: map[changedKey][]string{}}
		p := config.Project{Name: projAlpha}
		for range 3 {
			if _, err := s.changedFiles(t.Context(), p, 7); err != nil {
				t.Fatal(err)
			}
		}
		if ch.reads != 1 {
			t.Errorf("file reads = %d, want 1 for one head", ch.reads)
		}
		ch.head = "h2"
		if _, err := s.changedFiles(t.Context(), p, 7); err != nil || ch.reads != 2 {
			t.Errorf("after a new head: reads = %d, err = %v, want 2 reads", ch.reads, err)
		}
	})

	t.Run("CH-25_a_task_without_allowed_paths_does_not_overlap", func(t *testing.T) {
		h := overlapSetup(t, &fakeChanges{files: []string{changedFile}})
		h.addTogether(scoped(ownerTask("b1"), "internal/sched/"), ownerTask("b2"))
		wantSecond(t, h.startedAfter(2), "b2")
	})
}
