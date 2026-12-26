package api

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

const (
	earlyID    = "early"
	lateID     = "late"
	askedTable = "Which table?"
)

func TestUIR13StageAndAttention(t *testing.T) {
	asked := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	run := func(task, state string, res *wire.Result) wire.Run {
		return wire.Run{ID: task + "-1", TaskID: task, Number: 1, State: state, Result: res}
	}
	tests := []struct {
		name     string
		task     wire.Task
		snap     wire.Snapshot
		decision bool
		stage    string
		want     *wire.Attention
	}{
		{name: "queued task moves on its own", task: wire.Task{ID: "a", State: string(model.TaskQueued)}, stage: wire.StageQueued},
		{name: "running task", task: wire.Task{ID: "a", State: string(model.TaskRunning)}, stage: wire.StageRunning},
		{name: "post_merge is merging", task: wire.Task{ID: "a", State: string(model.TaskPostMerge)}, stage: wire.StageMerging},
		{name: "open decision task is the owner's", task: wire.Task{ID: "a", State: string(model.TaskRunning)}, decision: true, stage: wire.StageOwner},
		{
			name: "UI-37 a pending go confirmation comes before the go", task: wire.Task{ID: "a", State: string(model.TaskGating),
				GateVerdict: &wire.GateVerdict{Ready: true, Summary: "GREEN fix"}}, stage: wire.StageOwner,
			snap: wire.Snapshot{Confirmations: []wire.Confirmation{{ID: "cf-1", Action: string(model.ConfirmGo), Task: "a", Status: string(model.ConfirmPending)}}},
			want: &wire.Attention{Kind: wire.AttentionConfirm, Owner: true, Reason: "go waits for your confirmation cf-1"},
		},
		{
			name: "UI-37 a pending cancel confirmation comes before a question", task: wire.Task{ID: "a", State: string(model.TaskRunning)},
			stage: wire.StageOwner,
			snap: wire.Snapshot{Confirmations: []wire.Confirmation{{ID: "cf-2", Action: string(model.ConfirmCancel), Task: "a", Status: string(model.ConfirmPending)}},
				Questions: []wire.Question{{ID: "q1", TaskID: "a", Question: askedTable, AskedAt: asked}}},
			want: &wire.Attention{Kind: wire.AttentionConfirm, Owner: true, Reason: "cancel waits for your confirmation cf-2"},
		},
		{
			name: "UI-37 another task's confirmation changes nothing", task: wire.Task{ID: "a", State: string(model.TaskRunning)},
			stage: wire.StageRunning,
			snap:  wire.Snapshot{Confirmations: []wire.Confirmation{{ID: "cf-3", Action: string(model.ConfirmGo), Task: "b", Status: string(model.ConfirmPending)}}},
		},
		{
			name: "an open question comes first", task: wire.Task{ID: "a", State: string(model.TaskNeedsOwner)}, stage: wire.StageOwner,
			snap: wire.Snapshot{Questions: []wire.Question{
				{ID: "q1", TaskID: "a", Question: "old?", AskedAt: asked},
				{ID: "q2", TaskID: "a", Question: "Ship it?\nsecond line", AskedAt: asked.Add(time.Minute)},
			}},
			want: &wire.Attention{Kind: wire.AttentionQuestion, Owner: true, Reason: "Ship it?"},
		},
		{
			name: "UI-R13 queued task with an open question is the owner's", task: wire.Task{ID: "a", State: string(model.TaskQueued)},
			snap:  wire.Snapshot{Questions: []wire.Question{{ID: "q1", TaskID: "a", Question: askedTable, AskedAt: asked}}},
			stage: wire.StageOwner, want: &wire.Attention{Kind: wire.AttentionQuestion, Owner: true, Reason: askedTable},
		},
		{
			name: "UI-R13 running task with an open question is the owner's", task: wire.Task{ID: "a", State: string(model.TaskRunning)},
			snap:  wire.Snapshot{Questions: []wire.Question{{ID: "q1", TaskID: "a", Question: askedTable, AskedAt: asked}}},
			stage: wire.StageOwner, want: &wire.Attention{Kind: wire.AttentionQuestion, Owner: true, Reason: askedTable},
		},
		{
			name: "UI-R13 done task with a stale question stays done", task: wire.Task{ID: "a", State: string(model.TaskDone)},
			snap:  wire.Snapshot{Questions: []wire.Question{{ID: "q1", TaskID: "a", Question: askedTable, AskedAt: asked}}},
			stage: wire.StageDone, want: &wire.Attention{Kind: wire.AttentionQuestion, Owner: true, Reason: askedTable},
		},
		{
			name: "needs_owner without a question is stuck", task: wire.Task{ID: "a", State: string(model.TaskNeedsOwner)}, stage: wire.StageOwner,
			want: &wire.Attention{Kind: wire.AttentionAsks, Reason: "asks you, but no open question is recorded"},
		},
		{
			name: "failed names the run's result", task: wire.Task{ID: "a", State: string(model.TaskFailed)}, stage: wire.StageOwner,
			snap: wire.Snapshot{Runs: []wire.Run{run("a", string(model.RunFailed), &wire.Result{Text: "tests red"})}},
			want: &wire.Attention{Kind: wire.AttentionFailed, Owner: true, Reason: "tests red"},
		},
		{
			name: "failed without a result names the run state", task: wire.Task{ID: "a", State: string(model.TaskFailed)}, stage: wire.StageOwner,
			snap: wire.Snapshot{Runs: []wire.Run{run("a", string(model.RunTimedOut), nil)}},
			want: &wire.Attention{Kind: wire.AttentionFailed, Owner: true, Reason: "run timed out"},
		},
		{
			name: "ready verdict waits for the go", stage: wire.StageGating,
			task: wire.Task{ID: "a", State: string(model.TaskGating), GateVerdict: &wire.GateVerdict{Ready: true, Summary: "GREEN fix"}},
			want: &wire.Attention{Kind: wire.AttentionGo, Owner: true, Reason: "ready for your go: GREEN fix"},
		},
		{
			name: "red verdict is stuck, not the owner's", stage: wire.StageGating,
			task: wire.Task{ID: "a", State: string(model.TaskGating), GateVerdict: &wire.GateVerdict{State: string(model.VerdictRed), Summary: "RED: failed: build"}},
			want: &wire.Attention{Kind: wire.AttentionCIRed, Reason: reasonCIRed},
		},
		{name: "pending gate has no attention", stage: wire.StageGating,
			task: wire.Task{ID: "a", State: string(model.TaskGating), GateVerdict: &wire.GateVerdict{State: "pending"}}},
		{
			name: "paused task is stuck", task: wire.Task{ID: "a", State: string(model.TaskPaused)}, stage: wire.StageOwner,
			want: &wire.Attention{Kind: wire.AttentionPaused, Reason: "the task is paused"},
		},
		{
			name: "a wait on a canceled task is the owner's to drop", stage: wire.StageOwner,
			task: wire.Task{ID: "a", State: string(model.TaskQueued), After: []string{"b"}},
			snap: wire.Snapshot{Tasks: []wire.Task{{ID: "b", State: string(model.TaskCanceled)}}},
			want: &wire.Attention{Kind: wire.AttentionDeadWait, Owner: true, Dead: []string{"b"}, Reason: "waits for b, which will not finish"},
		},
		{
			name: "a wait on a failed task is stuck, the failed task is the item", stage: wire.StageQueued,
			task: wire.Task{ID: "a", State: string(model.TaskQueued), After: []string{"b"}},
			snap: wire.Snapshot{Tasks: []wire.Task{{ID: "b", State: string(model.TaskFailed)}}},
			want: &wire.Attention{Kind: wire.AttentionDeadWait, Dead: []string{"b"}, Reason: "waits for b, which will not finish"},
		},
		{
			name: "a held queued task is held", stage: wire.StageQueued,
			task: wire.Task{ID: "a", State: string(model.TaskQueued), Waiting: &wire.Waiting{Kind: string(model.WaitHold), Short: "held"}},
			want: &wire.Attention{Kind: wire.AttentionHeld, Reason: "held"},
		},
		{
			name: "WD-30 an undriven running task needs you and names its repair", stage: wire.StageOwner,
			task: wire.Task{ID: "a", State: string(model.TaskRunning), Undriven: &wire.Undriven{Since: asked,
				Repair: string(model.RepairTakeReport), Detail: "run a-1 reported, nothing acts on its late done_pr"}},
			want: &wire.Attention{Kind: wire.AttentionUndriven, Owner: true, Repair: string(model.RepairTakeReport),
				Reason: "nothing drives it: run a-1 reported, nothing acts on its late done_pr; repair: fanin task repair a (take the report)"},
		},
		{
			name: "WD-30 an open question outranks the undriven flag", stage: wire.StageOwner,
			task: wire.Task{ID: "a", State: string(model.TaskGating), Undriven: &wire.Undriven{Since: asked,
				Repair: string(model.RepairRetryGate), Detail: askedTable}},
			snap: wire.Snapshot{Questions: []wire.Question{{ID: "q1", TaskID: "a", Question: askedTable, AskedAt: asked}}},
			want: &wire.Attention{Kind: wire.AttentionQuestion, Owner: true, Reason: askedTable},
		},
		{name: "a task waiting for a slot is not stuck", stage: wire.StageQueued,
			task: wire.Task{ID: "a", State: string(model.TaskQueued), Waiting: &wire.Waiting{Kind: string(model.WaitSlotsBusy), Short: "all 1 slots busy"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			snap := tc.snap
			snap.Tasks = append([]wire.Task{tc.task}, snap.Tasks...)
			if tc.decision {
				snap.Board = []wire.BoardProject{{Decisions: []wire.BoardTask{{ID: tc.task.ID}}}}
			}
			setStages(&snap)
			got := snap.Tasks[0]
			if got.Stage != tc.stage {
				t.Errorf("stage = %q, want %q", got.Stage, tc.stage)
			}
			if diff := cmp.Diff(tc.want, got.Attention); diff != "" {
				t.Errorf("attention mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestUIR13MergedToday(t *testing.T) {
	now := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	done := []model.Task{
		{ID: "old", Project: "p", Title: "yesterday", UpdatedAt: now.Add(-20 * time.Hour)},
		{ID: earlyID, Project: "p", Title: earlyID, UpdatedAt: now.Add(-14 * time.Hour)},
		{ID: lateID, Project: "q", Title: lateID, UpdatedAt: now.Add(-time.Hour)},
	}
	got := mergedToday(done, now)
	var ids []string
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	if diff := cmp.Diff([]string{lateID, earlyID}, ids); diff != "" {
		t.Errorf("merged today (-want +got):\n%s", diff)
	}
	if got := mergedToday(nil, now); got == nil || len(got) != 0 {
		t.Errorf("no done task must give an empty list, got %#v", got)
	}
}

func TestUIR13SlotsNote(t *testing.T) {
	info := wire.ProjectInfo{Name: "p", MaxParallel: 2, SlotsUsed: 3}
	fix := []wire.Task{{ID: "f", Project: "p", State: string(model.TaskRunning), FixLane: true}}
	for _, tc := range []struct {
		name  string
		info  wire.ProjectInfo
		tasks []wire.Task
		want  string
	}{
		{"within the limit", wire.ProjectInfo{Name: "p", MaxParallel: 2, SlotsUsed: 2}, nil, ""},
		{"no limit configured", wire.ProjectInfo{Name: "p", SlotsUsed: 3}, nil, ""},
		{"fix lane passes the limit", info, fix, "3 slots in use, limit 2: a fix-lane task passes max_parallel"},
		{"CH-54 a gate return uses a return slot", wire.ProjectInfo{Name: "p", MaxParallel: 2, ReturnSlots: 1, SlotsUsed: 3}, nil,
			"3 slots in use, limit 2: a gate return uses one of the 1 return_slots past max_parallel"},
		{"CH-54 past the return slots the limit was lowered", wire.ProjectInfo{Name: "p", MaxParallel: 2, ReturnSlots: 1, SlotsUsed: 4}, nil,
			"4 slots in use, limit 2: max_parallel was lowered below the runs in flight; no new task starts until they end"},
		{"limit lowered", info, nil, "3 slots in use, limit 2: max_parallel was lowered below the runs in flight; no new task starts until they end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := slotsNote(tc.info, tc.tasks); got != tc.want {
				t.Errorf("slotsNote = %q, want %q", got, tc.want)
			}
		})
	}
}

// see SCENARIOS UI-R13 and UI-R14c: a red gate names its real cause, and CI red only for failed checks.
func TestUIR13RedGateKind(t *testing.T) {
	tests := []struct {
		summary string
		kind    string
		reason  string
	}{
		{"RED: review: not ready", wire.AttentionReviewOpen, reasonReviewOpen},
		{"RED: no review for head abc123", wire.AttentionReviewOpen, reasonReviewOpen},
		{"RED: review has no verdict", wire.AttentionReviewOpen, reasonReviewOpen},
		{"RED: CONFLICTING", wire.AttentionConflict, reasonConflict},
		{"RED: failed: checks failure", wire.AttentionCIRed, reasonCIRed},
		{"RED: something the gate never said", wire.AttentionGateRed, reasonGateRed},
		{"RED: checks pending past the limit", wire.AttentionGateRed, reasonGateRed},
	}
	for _, tt := range tests {
		t.Run(tt.summary, func(t *testing.T) {
			task := wire.Task{ID: "a", State: string(model.TaskGating),
				GateVerdict: &wire.GateVerdict{State: string(model.VerdictRed), Summary: tt.summary}}
			got := attentionOf(task, &wire.Snapshot{}, nil)
			want := &wire.Attention{Kind: tt.kind, Reason: tt.reason}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("attentionOf mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS UI-R13: the attention kind follows the reason the verdict carries, never words in its summary.
func TestUIR13RedGateKindFromReason(t *testing.T) {
	tests := []struct {
		reason model.GateReason
		kind   string
		why    string
	}{
		{model.ReasonCIRed, wire.AttentionCIRed, reasonCIRed},
		{model.ReasonConflict, wire.AttentionConflict, reasonConflict},
		{model.ReasonReviewNotReady, wire.AttentionReviewOpen, reasonReviewOpen},
		{model.ReasonVerifyFailed, wire.AttentionGateRed, reasonGateRed},
		{model.ReasonClosed, wire.AttentionGateRed, reasonGateRed},
		{model.ReasonChecksPending, wire.AttentionGateRed, reasonGateRed},
	}
	for _, tt := range tests {
		t.Run(string(tt.reason), func(t *testing.T) {
			// The summary says "failed: " for every case: only the reason may decide.
			task := wire.Task{ID: "a", State: string(model.TaskGating), GateVerdict: &wire.GateVerdict{
				State: string(model.VerdictRed), Reason: string(tt.reason), Summary: "RED: PR is closed; failed: x"}}
			got := attentionOf(task, &wire.Snapshot{}, nil)
			want := &wire.Attention{Kind: tt.kind, Reason: tt.why}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("attentionOf mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
