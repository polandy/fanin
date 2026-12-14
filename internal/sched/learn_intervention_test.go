package sched

import (
	"context"
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// qInterventions is the owner_intervened read of the learn trigger.
const qInterventions = "'$.kind'"

// interventionOf is an owner_intervened event of kind for task id in project alpha.
func interventionOf(id model.TaskID, kind string) model.Event {
	return model.Event{Type: model.EventOwnerIntervened, Project: projAlpha, TaskID: id,
		Attrs: model.Attrs{model.AttrKind: kind}}
}

// interventions appends n owner_intervened events of kind in project alpha.
func (h *harness) interventions(n int, kind string) {
	h.t.Helper()
	for i := range n {
		h.appendEvents(interventionOf(model.TaskID("w"+string(rune('1'+i))), kind))
	}
}

// TestLearnInterventions: a recurring owner workaround kind is one more cause source of the learn trigger
// (SCENARIOS LR-10).
func TestLearnInterventions(t *testing.T) {
	cause := model.RedCause(model.InterventionHoldAdd)
	t.Run("LR-10_a_kind_at_the_threshold_queues_one_learn_task_and_a_second_pass_adds_none", func(t *testing.T) {
		h := newHarness(t, learnConfig(testConfig()))
		h.interventions(3, model.InterventionHoldAdd)
		h.interventions(2, model.InterventionTaskResume)
		h.start()
		p := h.s.projects[0]
		h.onLoop(func(ctx context.Context) { h.s.learnOnIntervened(ctx, p, model.InterventionHoldAdd) })
		h.onLoop(func(ctx context.Context) { h.s.learnOnIntervened(ctx, p, model.InterventionHoldAdd) })
		rows := h.learnRows(cause)
		if len(rows) != 1 || rows[0].Count != 3 || rows[0].Threshold != 3 {
			t.Fatalf("learn rows = %+v, want one queued by 3 interventions", rows)
		}
		task := h.task(rows[0].TaskID)
		if task.Title != learn.Title(cause) || !task.OwnerTask || task.State != model.TaskQueued {
			t.Errorf("task = %+v, want a queued learn task titled %q", task, learn.Title(cause))
		}
		for _, want := range []string{"w1", "w3", "fanin hold add", "Learned-Cause: hold_add", "fanind does it itself"} {
			if !strings.Contains(task.Prompt, want) {
				t.Errorf("prompt lacks %q:\n%s", want, task.Prompt)
			}
		}
		if got := h.learnRows(model.RedCause(model.InterventionTaskResume)); len(got) != 0 {
			t.Errorf("task_resume rows = %v, want none below the threshold", got)
		}
	})
	t.Run("LR-10_below_the_threshold_nothing_is_queued", func(t *testing.T) {
		h := newHarness(t, learnConfig(testConfig()))
		h.interventions(2, model.InterventionHoldAdd)
		h.start()
		p := h.s.projects[0]
		h.onLoop(func(ctx context.Context) { h.s.learnOnIntervened(ctx, p, model.InterventionHoldAdd) })
		if got := h.learnRows(cause); len(got) != 0 {
			t.Errorf("learn rows = %v, want none", got)
		}
	})
	t.Run("LR-10_the_owner_intervened_event_runs_the_trigger", func(t *testing.T) {
		h := newHarness(t, learnConfig(testConfig()))
		h.interventions(3, model.InterventionHoldAdd)
		h.start()
		h.onLoop(func(ctx context.Context) {
			if err := h.s.onStoreEvent(ctx, interventionOf("w1", model.InterventionHoldAdd)); err != nil {
				t.Error(err)
			}
		})
		if got := h.learnRows(cause); len(got) != 1 {
			t.Errorf("learn rows = %v, want one", got)
		}
	})
	t.Run("LR-10_learning_off_queues_nothing", func(t *testing.T) {
		cfg := learnConfig(testConfig())
		cfg.Projects[0].Learn.AllowedPaths = nil
		h := newHarness(t, cfg)
		h.interventions(3, model.InterventionHoldAdd)
		h.start()
		p := h.s.projects[0]
		h.onLoop(func(ctx context.Context) { h.s.learnOnIntervened(ctx, p, model.InterventionHoldAdd) })
		if got := h.learnRows(cause); len(got) != 0 {
			t.Errorf("learn rows = %v, want none while learning is off", got)
		}
	})
}

// TestLearnInterventionFaults: an unreadable event read is logged and adds no cause (SCENARIOS LR-10).
func TestLearnInterventionFaults(t *testing.T) {
	r := newLearnRig(t, nil)
	err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		for i := range 3 {
			if _, err := tx.AppendEvent(ctx, interventionOf(model.TaskID("w"+string(rune('1'+i))),
				model.InterventionHoldAdd)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	r.s.d.Log = slog.New(slog.NewTextHandler(&logged, nil))
	r.failQuery(qInterventions, 1)
	cause := model.RedCause(model.InterventionHoldAdd)
	if err := r.s.learn(t.Context(), learnProject(), cause); !errors.Is(err, errStoreFault) {
		t.Errorf("learn = %v, want the store fault", err)
	}
	r.failQuery(qInterventions, 1)
	r.s.learnOnIntervened(t.Context(), learnProject(), model.InterventionHoldAdd)
	if !strings.Contains(logged.String(), "no learn task queued") {
		t.Errorf("log = %q, want the failed trigger logged", logged.String())
	}
	r.failQuery("", 0)
	rows, err := r.st.LearnOf(t.Context(), projAlpha, cause)
	if err != nil || len(rows) != 0 {
		t.Errorf("learn rows = %v, %v; want none", rows, err)
	}
}
