package sched

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// queueRow is the part of a model.QueueEntry the tests compare.
type queueRow struct {
	ID       model.TaskID
	Position int
	Overlap  bool
	Wait     model.WaitKind
}

func rowsOf(q model.ProjectQueue) []queueRow {
	out := []queueRow{}
	for _, e := range q.Entries {
		r := queueRow{ID: e.Task.ID, Position: e.Position, Overlap: e.Overlap}
		if e.Wait != nil {
			r.Wait = e.Wait.Kind
		}
		out = append(out, r)
	}
	return out
}

func TestQueueView(t *testing.T) {
	p := config.Project{Name: projAlpha, MaxParallel: 1}
	task := func(id model.TaskID, rank int64, mod func(*model.Task)) model.Task {
		t := model.Task{ID: id, Project: projAlpha, State: model.TaskQueued, Rank: rank, Priority: model.PriorityNormal}
		if mod != nil {
			mod(&t)
		}
		return t
	}
	busy := model.Waiting{Kind: model.WaitSlotsBusy}
	paused := model.Waiting{Kind: model.WaitProjectPaused}
	pred := model.Waiting{Kind: model.WaitPredecessor, Root: "a1"}
	cases := []struct {
		name    string
		ready   []model.Task
		queued  []model.Task
		overlap map[model.TaskID]bool
		waits   map[model.TaskID]model.Waiting
		wi      model.WaitInput
		want    []queueRow
	}{
		{name: "CH-47_high_then_rank_then_id", wi: model.WaitInput{Slots: 1},
			ready: []model.Task{task("a3", 3, nil), task("a2", 2, nil), task("a4", 1, func(t *model.Task) { t.Priority = model.PriorityHigh })},
			waits: map[model.TaskID]model.Waiting{"a2": busy, "a3": busy, "a4": busy},
			want:  []queueRow{{"a4", 1, false, busy.Kind}, {"a2", 2, false, busy.Kind}, {"a3", 3, false, busy.Kind}}},
		{name: "CH-47_fix_lane_queue_order_beats_rank",
			ready: []model.Task{task("a1", 1, nil), task("f2", 9, func(t *model.Task) { t.FixLane, t.FixLaneSeq = true, 2 }),
				task("f1", 8, func(t *model.Task) { t.FixLane, t.FixLaneSeq = true, 1 })},
			want: []queueRow{{"a1", 1, false, ""}, {"f1", 2, false, ""}, {"f2", 3, false, ""}}},
		{name: "CH-47_overlap_ranks_behind_the_disjoint_task",
			ready:   []model.Task{task("a1", 1, nil), task("a2", 2, nil)},
			overlap: map[model.TaskID]bool{"a1": true},
			want:    []queueRow{{"a2", 1, false, ""}, {"a1", 2, true, ""}}},
		{name: "CH-47_a_paused_project_keeps_the_order_and_names_the_pause", wi: model.WaitInput{Paused: true},
			ready: []model.Task{task("a2", 2, nil), task("a1", 1, nil)},
			waits: map[model.TaskID]model.Waiting{"a1": paused, "a2": paused},
			want:  []queueRow{{"a1", 1, false, paused.Kind}, {"a2", 2, false, paused.Kind}}},
		{name: "CH-47_a_task_waiting_on_an_after_has_no_position_and_follows_the_ready_ones",
			ready:  []model.Task{task("a3", 3, nil)},
			queued: []model.Task{task("a3", 3, nil), task("a2", 2, func(t *model.Task) { t.After = []model.TaskID{"a1"} })},
			waits:  map[model.TaskID]model.Waiting{"a2": pred},
			want:   []queueRow{{"a3", 1, false, ""}, {"a2", 0, false, pred.Kind}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Scheduler{projects: []config.Project{p}}
			s.publishQueue(p, tc.ready, tc.overlap, tc.wi, tc.queued, tc.waits)
			got := s.Queues()
			if len(got) != 1 {
				t.Fatalf("queues = %d, want 1", len(got))
			}
			if d := cmp.Diff(tc.want, rowsOf(got[0])); d != "" {
				t.Errorf("entries (-want +got):\n%s", d)
			}
			if got[0].Paused != tc.wi.Paused || got[0].MaxParallel != 1 {
				t.Errorf("queue = %+v, want paused %v and max_parallel 1", got[0], tc.wi.Paused)
			}
		})
	}
}

// The published order is the one nextTask starts: the harness starts the first entry.
func TestQueueViewMatchesPicker(t *testing.T) {
	parallel(t)
	t.Run("CH-47_the_loop_publishes_slot_full_and_predecessor_waits", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		blocked := ownerTask("a3")
		blocked.After = []model.TaskID{"a1"}
		h.addTask(blocked)
		var got []queueRow
		h.onLoopUntil(func() bool {
			qs := h.s.Queues()
			if len(qs) == 0 {
				return false
			}
			got = rowsOf(qs[0])
			return len(got) == 2 && got[0].Wait != "" && got[1].Wait != ""
		})
		want := []queueRow{{"a2", 1, false, model.WaitSlotsBusy}, {"a3", 0, false, model.WaitPredecessor}}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("entries (-want +got):\n%s", d)
		}
	})
}
