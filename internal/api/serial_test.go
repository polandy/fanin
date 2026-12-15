package api

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// serialInfo is testProjectInfo with alpha serial or not, and room for two active PRs.
func serialInfo(serial bool) ProjectResolver {
	return func(project string) (wire.ProjectInfo, error) {
		info, err := testProjectInfo(project)
		if project == projAlpha {
			info.MaxActivePRs, info.Serial = 2, serial
		}
		return info, err
	}
}

// see SCENARIOS CH-58: the snapshot names the asking task that holds a serial project, PR or not.
func TestSnapshotSerialWaiting(t *testing.T) {
	asking := model.Task{ID: "a1", State: model.TaskRunning}
	for _, tc := range []struct {
		name   string
		serial bool
		want   string
	}{
		{"CH-58_an_asking_task_without_a_PR_holds_a_serial_project", true,
			"waits on a1: serial project, one task at a time through its merge"},
		{"CH-59_without_serial_the_next_task_does_not_wait", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = serialInfo(tc.serial) })
			seedWait(t, e, asking, model.Task{ID: "a2"})
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "asks the owner")
			})
			snap := snapshot(t, e)
			if got := projectInfoOf(t, snap, projAlpha).Serial; got != tc.serial {
				t.Errorf("project_info.serial = %v, want %v", got, tc.serial)
			}
			w := waitingOf(t, snap, "a2")
			if tc.want == "" {
				if w != nil {
					t.Errorf("a2 waiting = %+v, want none", w)
				}
				return
			}
			if w == nil || w.Kind != string(model.WaitActivePR) || w.Text != tc.want {
				t.Errorf("a2 waiting = %+v, want kind %s, text %q", w, model.WaitActivePR, tc.want)
			}
		})
	}
}
