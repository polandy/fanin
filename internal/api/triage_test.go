package api

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestTriageField covers the triage class of the snapshot and the task list (see SCENARIOS TR-6).
func TestTriageField(t *testing.T) {
	t.Run("TR-6_the_latest_triage_class_reaches_the_snapshot_and_the_task_list", func(t *testing.T) {
		e, _ := newVerdictEnv(t, testLinks)
		gatingWith(t, e, projAlpha, "r1", "red #7: RED ci")
		gatingWith(t, e, projAlpha, "r2", "red #8: RED ci")
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			for _, class := range []string{"flaky", "capability"} {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTriaged, Project: projAlpha, TaskID: "r1",
					Detail: "triage " + class + ": why", Attrs: model.Attrs{model.AttrTriageClass: class}}); err != nil {
					return err
				}
			}
			return nil
		})
		snap := snapshot(t, e)
		for name, tasks := range map[string][]wire.Task{"snapshot read": snap.Tasks, "task list": openTasks(t, e)} {
			if got := taskOf(t, tasks, "r1").Triage; got != "capability" {
				t.Errorf("%s: task r1 triage = %q, want the latest class", name, got)
			}
			if got := taskOf(t, tasks, "r2").Triage; got != "" {
				t.Errorf("%s: task r2 triage = %q, want none", name, got)
			}
		}
	})
}
