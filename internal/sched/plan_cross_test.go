package sched

import (
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS XP-6
func TestXP_6_an_approved_plan_still_refuses_another_project(t *testing.T) {
	h, _ := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: extPlan("x1")}}})
	h.addTask(model.Task{ID: "x1", Project: projBash, Title: "o", Prompt: "o", OwnerTask: true, State: model.TaskBacklog})
	h.addTask(planTask("p1"))
	h.until(h.taskIn("p1", model.TaskFailed))
	if got := h.lastDetail("p1"); !strings.Contains(got, "a plan waits only on its own project") {
		t.Errorf("detail = %q, want the refusal of a wait on another project", got)
	}
	if _, err := h.st.Task(t.Context(), planSchemaID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("%s = %v, want ErrNotFound: nothing queued", planSchemaID, err)
	}
}
