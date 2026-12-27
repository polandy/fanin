package sched

import (
	"context"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS CH-78: a handover takes the relation of the spent run over.
func TestStackHandover(t *testing.T) {
	t.Run("CH-78_a_handover_of_a_stacked_run_carries_the_relation", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		want := r.stack(run.ID)
		r.onLoop(func(ctx context.Context) {
			if err := r.s.handOver(ctx, r.alpha(), run, "spent", model.RolloverStall, model.TaskPaused); err != nil {
				t.Errorf("handOver: %v", err)
			}
		})
		want.RunID = RunID("a2", 2)
		if diff := cmp.Diff(want, r.stack(RunID("a2", 2))); diff != "" {
			t.Errorf("CH-78: relation of the new run (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS CH-118, CH-119: the tasks that never start stacked.
func TestStackNever(t *testing.T) {
	r := newStackRig(t)
	r.stacked()
	p := r.alpha()
	later := afterTask("a2", "a1")
	never := map[string]struct {
		p    func(*config.Project)
		task func(*model.Task)
	}{
		"CH-118_a_task_of_another_project":  {p: func(p *config.Project) { p.Name = "elsewhere" }},
		"CH-118_an_opencode_task":           {task: func(t *model.Task) { t.WorkerKind = intake.KindOpencode }},
		"CH-118_a_fix_lane_task":            {task: func(t *model.Task) { t.FixLane = true }},
		"CH-118_a_task_of_another_shape":    {task: func(t *model.Task) { t.Shape = model.ShapeAnalysis }},
		"CH-118_a_task_with_its_own_branch": {task: func(t *model.Task) { t.Branch = "wip/a9" }},
		"CH-118_a_task_with_its_own_PR":     {task: func(t *model.Task) { t.PR = 5 }},
	}
	t.Run("CH-118_a_plain_task_stacks", func(t *testing.T) {
		if _, ok, err := r.s.stackOf(t.Context(), p, freshTask(), nil); err != nil || !ok {
			t.Fatalf("stackOf = %v, %v, want a relation", ok, err)
		}
	})
	t.Run("CH-118_a_task_with_an_earlier_run", func(t *testing.T) {
		later.Shape = model.ShapePR
		if _, ok, err := r.s.stackOf(t.Context(), p, later, nil); err != nil || ok {
			t.Errorf("stackOf = %v, %v, want none", ok, err)
		}
	})
	for name, c := range never {
		t.Run(name, func(t *testing.T) {
			task, proj := freshTask(), p
			if c.task != nil {
				c.task(&task)
			}
			if c.p != nil {
				c.p(&proj)
			}
			if _, ok, err := r.s.stackOf(t.Context(), proj, task, nil); err != nil || ok {
				t.Errorf("stackOf = %v, %v, want none", ok, err)
			}
		})
	}
}

// see SCENARIOS CH-119: how a stacked holder changes the admission of the others.
func TestStackAdmission(t *testing.T) {
	t.Run("CH-119_the_holder_on_a_predecessor_is_marked", func(t *testing.T) {
		r := newStackRig(t)
		r.stacked()
		got, err := r.s.markStacks(t.Context(), r.alpha(), []model.OpenPR{{Task: "a1"}, {Task: "a2"}, {Task: "a3"}})
		if err != nil {
			t.Fatal(err)
		}
		if on := []model.TaskID{got[0].StackOn, got[1].StackOn, got[2].StackOn}; !cmp.Equal(on, []model.TaskID{"", "a1", ""}) {
			t.Errorf("StackOn = %q, want only the stacked holder marked", on)
		}
	})

	t.Run("CH-119_the_predecessor_is_the_only_holder_a_stacked_task_ignores", func(t *testing.T) {
		r := newStackRig(t)
		r.start()
		open := []model.OpenPR{{Task: "a1"}, {Task: "a3"}}
		got, err := r.s.withoutPredecessor(t.Context(), r.alpha(), freshTask(), open)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Task != "a3" {
			t.Errorf("holders of a stacked task = %v, want only a3", got)
		}
		got, err = r.s.withoutPredecessor(t.Context(), r.alpha(), ownerTask("a4"), open)
		if err != nil || len(got) != 2 {
			t.Errorf("holders of a task without a relation = %v, %v, want both", got, err)
		}
	})

	t.Run("CH-119_a_task_whose_after_task_moved_on_is_refused", func(t *testing.T) {
		r := newStackRig(t)
		r.start()
		task := freshTask()
		if _, ok, err := r.s.stackStart(t.Context(), r.alpha(), task); err != nil || !ok {
			t.Fatalf("stackStart = %v, %v, want a start", ok, err)
		}
		r.sql(`UPDATE tasks SET state = 'running' WHERE id = 'a1'`)
		if _, ok, err := r.s.stackStart(t.Context(), r.alpha(), task); err != nil || ok {
			t.Errorf("stackStart after the predecessor left gating = %v, %v, want refused", ok, err)
		}
		r.sql(`UPDATE tasks SET state = 'done' WHERE id = 'a1'`)
		if _, ok, err := r.s.stackStart(t.Context(), r.alpha(), task); err != nil || !ok {
			t.Errorf("stackStart after the predecessor finished = %v, %v, want a plain start", ok, err)
		}
	})

	t.Run("CH-119_the_predecessor_fix_round_starts_beside_the_stacked_holder", func(t *testing.T) {
		r := newStackRig(t)
		r.stacked()
		var fix, other model.Admission
		var open []model.OpenPR
		r.onLoop(func(ctx context.Context) {
			v, err := r.s.Admission.host.view(ctx, r.alpha())
			if err != nil {
				t.Errorf("view: %v", err)
				return
			}
			if open, err = r.s.Admission.openPRsOf(ctx, r.alpha(), v); err != nil {
				t.Errorf("openPRsOf: %v", err)
			}
			if fix, err = r.s.admit(ctx, r.alpha(), r.task("a1")); err != nil {
				t.Errorf("admit a1: %v", err)
			}
			if other, err = r.s.admit(ctx, r.alpha(), ownerTask("a3")); err != nil {
				t.Errorf("admit a3: %v", err)
			}
		})
		if i := slices.IndexFunc(open, func(o model.OpenPR) bool { return o.Task == "a2" }); i < 0 || open[i].StackOn != "a1" {
			t.Errorf("holders = %+v, want the stacked a2 marked as on a1", open)
		}
		if !fix.Admit {
			t.Errorf("admission of the predecessor = %+v, want admitted beside its stacked task", fix)
		}
		if other.Admit {
			t.Error("admission of an unrelated task = admitted, want held by the stacked holder in a serial project")
		}
	})
}
