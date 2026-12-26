package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const changedFile = "internal/sched/dispatch.go"

// fakeChanges answers the head and changed files of every PR, or err, and counts the file reads. A non-nil
// release holds each file read, after a send on entered, until release closes.
type fakeChanges struct {
	head    string
	files   []string
	err     error
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	reads   int
}

func (f *fakeChanges) PRView(context.Context, config.Project, int) (forge.PR, error) {
	offLoop("Changes.PRView")
	return forge.PR{HeadSHA: f.head}, nil
}

func (f *fakeChanges) PRFiles(ctx context.Context, _ config.Project, _ int) ([]string, error) {
	offLoop("Changes.PRFiles")
	f.mu.Lock()
	f.reads++
	f.mu.Unlock()
	if f.release != nil {
		select {
		case f.entered <- struct{}{}:
		case <-ctx.Done():
		}
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.files, f.err
}

func (f *fakeChanges) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// pr7 is the overlap cache key of a1's PR.
var pr7 = prKey{project: projAlpha, pr: 7}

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
	if ch.release == nil {
		h.onLoopUntil(func() bool { e := h.s.changed[pr7]; return !e.asked.IsZero() && !e.reading })
	}
	return h
}

// addTogether creates the tasks in one transaction, a second apart: a full ReconcileEvery could flag a1 undriven.
func (h *harness) addTogether(tasks ...model.Task) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, task := range tasks {
			task.Project, task.Shape = projAlpha, model.ShapePR
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
			h.clk.Advance(time.Second)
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
	parallel(t)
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
		h.addTogether(scoped(ownerTask("b2"), "docs/"), fix)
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

	t.Run("CH-25_a_task_without_allowed_paths_does_not_overlap", func(t *testing.T) {
		h := overlapSetup(t, &fakeChanges{files: []string{changedFile}})
		h.addTogether(scoped(ownerTask("b1"), "internal/sched/"), ownerTask("b2"))
		wantSecond(t, h.startedAfter(2), "b2")
	})
}

// bareOverlap is a scheduler that only ranks overlap, with ch as its PRs, on a manual clock.
func bareOverlap(ch *fakeChanges) (*Scheduler, *clock.Manual, *syncBuffer) {
	clk, logs := clock.NewManual(epoch), &syncBuffer{}
	return &Scheduler{d: Deps{PRs: ch, Clock: clk, Log: slog.New(slog.NewTextHandler(logs, nil))},
		changed: map[prKey]prFiles{}, done: make(chan func(context.Context))}, clk, logs
}

// applyPosted runs the next func a background read posts, as the loop would.
func applyPosted(t *testing.T, s *Scheduler) {
	t.Helper()
	select {
	case fn := <-s.done:
		fn(t.Context())
	case <-t.Context().Done():
		t.Fatal("no posted read")
	}
}

func TestOverlapOffLoop(t *testing.T) {
	parallel(t)
	p := config.Project{Name: projAlpha}
	open := []model.OpenPR{{Task: "a1", PR: 7, Class: model.ClassActive}}
	ready := []model.Task{scoped(ownerTask("b1"), "internal/sched/")}

	t.Run("CH-41_a_cold_cache_ranks_without_and_requests_a_read", func(t *testing.T) {
		s, _, _ := bareOverlap(&fakeChanges{files: []string{changedFile}})
		if got := s.overlapping(t.Context(), p, ready, open, nil); len(got) != 0 {
			t.Errorf("cold overlapping = %v, want none", got)
		}
		if e := s.changed[pr7]; !e.reading {
			t.Errorf("entry = %+v, want a read requested", e)
		}
		applyPosted(t, s)
		if got := s.overlapping(t.Context(), p, ready, open, nil); !got["b1"] {
			t.Errorf("warm overlapping = %v, want b1 deferred", got)
		}
	})

	t.Run("CH-41_a_read_is_requested_once_per_refresh", func(t *testing.T) {
		ch := &fakeChanges{files: []string{changedFile}}
		s, clk, _ := bareOverlap(ch)
		s.overlapping(t.Context(), p, ready, open, nil)
		s.overlapping(t.Context(), p, ready, open, nil)
		applyPosted(t, s)
		s.overlapping(t.Context(), p, ready, open, nil)
		if got := ch.readCount(); got != 1 {
			t.Errorf("reads = %d, want 1 within the refresh interval", got)
		}
		clk.Advance(OverlapRefresh)
		s.overlapping(t.Context(), p, ready, open, nil)
		applyPosted(t, s)
		if got := ch.readCount(); got != 2 {
			t.Errorf("reads = %d, want 2 after the refresh interval", got)
		}
	})

	t.Run("CH-41_a_stale_entry_ranks_without", func(t *testing.T) {
		s, clk, _ := bareOverlap(&fakeChanges{files: []string{changedFile}, err: nil})
		s.overlapping(t.Context(), p, ready, open, nil)
		applyPosted(t, s)
		clk.Advance(OverlapFresh)
		if got := s.overlapping(t.Context(), p, ready, open, nil); len(got) != 0 {
			t.Errorf("stale overlapping = %v, want none", got)
		}
	})

	t.Run("CH-41_a_failed_read_leaves_no_files_and_logs_once", func(t *testing.T) {
		ch := &fakeChanges{err: errors.New("forge down")}
		s, _, logs := bareOverlap(ch)
		s.overlapping(t.Context(), p, ready, open, nil)
		applyPosted(t, s)
		asked := s.changed[pr7].asked
		if got := s.overlapping(t.Context(), p, ready, open, nil); len(got) != 0 {
			t.Errorf("overlapping = %v, want none after a failed read", got)
		}
		if e := s.changed[pr7]; e.reading || !e.asked.Equal(asked) || e.files != nil {
			t.Errorf("entry = %+v, want no files and no new read within the refresh interval", e)
		}
		if n := strings.Count(logs.String(), "changed files of an active PR unreadable"); n != 1 {
			t.Errorf("log = %q, want the failed read logged once", logs.String())
		}
	})

	t.Run("CH-41_a_closed_PR_drops_its_entry", func(t *testing.T) {
		s, _, _ := bareOverlap(&fakeChanges{files: []string{changedFile}})
		s.overlapping(t.Context(), p, ready, open, nil)
		s.overlapping(t.Context(), p, ready, nil, nil)
		applyPosted(t, s)
		if _, ok := s.changed[pr7]; ok {
			t.Errorf("changed = %v, want the closed PR's entry gone", s.changed)
		}
	})

	t.Run("CH-41_the_loop_serves_posts_while_a_read_hangs", func(t *testing.T) {
		ch := &fakeChanges{files: []string{changedFile}, entered: make(chan struct{}, 1), release: make(chan struct{})}
		h := overlapSetup(t, ch)
		t.Cleanup(func() { close(ch.release) })
		select {
		case <-ch.entered:
		case <-t.Context().Done():
			t.Fatal("no read started")
		}
		h.onLoop(func(context.Context) {})
		h.addTogether(scoped(ownerTask("b1"), "internal/sched/"), scoped(ownerTask("b2"), "docs/"))
		wantSecond(t, h.startedAfter(2), "b1")
	})
}
