package api

import (
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const effortLevel = "xhigh"

// see SCENARIOS AW-58
func TestSnapshotEffort(t *testing.T) {
	t.Run("AW-58_the_snapshot_run_carries_the_effort", func(t *testing.T) {
		run := model.Run{ID: "a1-1", TaskID: "a1", Budget: model.Budget{Effort: effortLevel}}
		if got := runDTO(run, model.Task{ID: "a1"}, nil).Budget.Effort; got != effortLevel {
			t.Errorf("run effort = %q, want %s", got, effortLevel)
		}
	})
}
