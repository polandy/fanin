package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// queryFault fails the store queries that contain match, after the first skip of them, while set.
type queryFault struct {
	mu    sync.Mutex
	match string
	skip  int
}

func (q *queryFault) read(query string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.match == "" || !strings.Contains(query, q.match) {
		return nil
	}
	if q.skip > 0 {
		q.skip--
		return nil
	}
	return errStoreFault
}

func (q *queryFault) set(match string, skip int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.match, q.skip = match, skip
}

// queryFaulted is a started harness on testConfig whose store fails the queries its fault is set to.
func queryFaulted(t *testing.T) (*harness, *queryFault) {
	h := newHarness(t, testConfig())
	q := &queryFault{}
	h.storeOpts = append(h.storeOpts, store.WithReadHook(q.read))
	h.reopen()
	h.unchecked.Store(true)
	h.start()
	return h, q
}

// failedOn runs step on the loop with the queries containing match failing after the first skip; it returns step's error.
func (h *harness) failedOn(q *queryFault, match string, skip int, step func(context.Context) error) error {
	h.t.Helper()
	var err error
	h.onLoop(func(ctx context.Context) {
		q.set(match, skip)
		err = step(ctx)
		q.set("", 0)
	})
	return err
}

// see SCENARIOS WD-8
func TestUnreadableStoreBranches(t *testing.T) {
	const (
		holdsQuery  = "FROM holds"
		runsQuery   = "FROM runs WHERE task_id"
		taskQuery   = "FROM tasks WHERE id"
		tasksQuery  = "FROM tasks WHERE project"
		timersQuery = "FROM timers"
		qsQuery     = "FROM owner_questions"
		dupsQuery   = "WHERE duplicate_of"
	)
	for _, c := range []struct {
		name  string
		setup func(*harness)
		match string
		skip  int
		step  func(*harness, context.Context) error
		want  string
	}{
		{"armed_timers_fail_arming_the_ci_holds", nil, timersQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.armCIHolds(ctx, projAlpha) }, "read the armed timers"},
		{"task_fails_its_reconcile", nil, taskQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.reconcile(ctx, "a1") }, "read task a1"},
		{"runs_fail_a_cancel", nil, runsQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.cancelled(ctx, h.alpha(), "a1") }, "runs of cancelled task a1"},
		{"ready_tasks_fail_the_fix_lane_pick", addLaneTask, tasksQuery, 1,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.fixLaneTask(ctx, h.alpha()); return err },
			"read the ready tasks"},
		{"holds_fail_the_fix_lane_pick", addLaneTask, holdsQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.fixLaneTask(ctx, h.alpha()); return err },
			"read the holds"},
		{"armed_timers_fail_a_hold_set_event", nil, timersQuery, 0,
			storeEvent(model.Event{Type: model.EventHoldSet, Project: projAlpha, TaskID: "a1"}), "read the armed timers"},
		{"questions_fail_a_question_answered_event", nil, qsQuery, 0,
			storeEvent(model.Event{Type: model.EventQuestionAnswered, Project: projAlpha, TaskID: "a1", RunID: RunID("a1", 1)}),
			"read the questions of a1"},
		{"duplicates_fail_a_merged_event", nil, dupsQuery, 0,
			storeEvent(model.Event{Type: model.EventMerged, Project: projAlpha, TaskID: "a1"}), errStoreFault.Error()},
		{"nothing_but_a_duplicate_of_a_task_without_runs_notes_no_worker", addDuplicate, "", 0,
			storeEvent(model.Event{Type: model.EventFixDuplicate, Project: projAlpha, TaskID: "d2"}), ""},
	} {
		t.Run("WD-8_unreadable_"+c.name, func(t *testing.T) {
			h, q := queryFaulted(t)
			if c.setup != nil {
				c.setup(h)
			}
			h.quiet()
			err := h.failedOn(q, c.match, c.skip, func(ctx context.Context) error { return c.step(h, ctx) })
			if c.want == "" && err != nil || c.want != "" && (!errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("step = %v, want an error containing %q", err, c.want)
			}
		})
	}
}

// storeEvent is the step that applies ev on the loop.
func storeEvent(ev model.Event) func(*harness, context.Context) error {
	return func(h *harness, ctx context.Context) error { return h.s.onStoreEvent(ctx, ev) }
}

// addDuplicate queues d1 and its duplicate d2 behind a hold that keeps both from dispatch.
func addDuplicate(h *harness) {
	h.setHold(model.HoldStop, "")
	h.addTask(ownerTask("d1"))
	h.addTask(ownerTask("d2"))
	h.sql(`UPDATE tasks SET duplicate_of = 'd1' WHERE id = 'd2'`)
}

// addLaneTask queues fix-lane task l1 behind a hold that keeps it from dispatch.
func addLaneTask(h *harness) {
	h.setHold(model.HoldStop, "")
	task := ownerTask("l1")
	task.FixLane = true
	h.addTask(task)
}

func TestPureBranches(t *testing.T) {
	t.Run("WD-10_a_reconciled_detail_of_no_late_lead_is_not_late", func(t *testing.T) {
		if isLateReason("gate: green") {
			t.Error("isLateReason(gate: green) = true, want false")
		}
	})
	t.Run("WD-14_the_deadlock_text_names_the_first_skips_and_counts_the_rest", func(t *testing.T) {
		var skips []model.Skip
		for range stalledListMax + 2 {
			skips = append(skips, model.Skip{Task: "a1"})
		}
		if got := deadlockText(projAlpha, skips); !strings.Contains(got, "And 2 more.") {
			t.Errorf("deadlockText = %q, want it to count the 2 skips past the list", got)
		}
	})
}
