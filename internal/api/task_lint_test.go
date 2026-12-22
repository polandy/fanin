package api

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

func TestPostTasksDryRunAndAcceptIN27(t *testing.T) {
	ctx := context.Background()
	t.Run("IN-27_dry_run_answers_the_check_and_queues_nothing", func(t *testing.T) {
		in := &fakeIntake{checked: intake.Checked{Lane: "ui", Warnings: []model.IntakeWarning{{Code: intake.WarnNoTests, Message: "m"}}}}
		_, c := startTaskAPI(t, in)
		got, err := c.CheckTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x"})
		if err != nil {
			t.Fatalf("CheckTask: %v", err)
		}
		want := wire.TaskCheck{Lane: "ui", Warnings: []wire.IntakeWarning{{Code: intake.WarnNoTests, Message: "m"}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("answer (-want +got):\n%s", diff)
		}
		if len(in.checks) != 1 || len(in.got) != 0 {
			t.Errorf("checks %d, adds %d; want one check and no add", len(in.checks), len(in.got))
		}
	})
	t.Run("IN-26_accept_warnings_reaches_intake", func(t *testing.T) {
		in := &fakeIntake{}
		_, c := startTaskAPI(t, in)
		if _, err := c.AddTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", AcceptWarnings: true}); err != nil {
			t.Fatalf("AddTask: %v", err)
		}
		if len(in.got) != 1 || !in.got[0].AcceptWarnings || !in.got[0].Check {
			t.Errorf("request = %+v; want accept_warnings and the check on", in.got)
		}
	})
}
