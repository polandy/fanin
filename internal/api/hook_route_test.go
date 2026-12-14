package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

func TestHookRoute(t *testing.T) {
	ctx := context.Background()

	t.Run("AW-21_tool_call_is_a_heartbeat", func(t *testing.T) {
		e := newReportEnv(t, true)
		ans, err := e.client(t, "r2", runToken).Hook(ctx, faninmcp.Hook{Event: faninmcp.HookTool})
		if err != nil || ans.Block {
			t.Fatalf("Hook = %+v, %v; want no block", ans, err)
		}
		if got := e.reported(t); len(got) != 0 {
			t.Errorf("events = %+v, want none; the heartbeat is telemetry (OB-15)", got)
		}
		rows, err := e.st.TaskBeats(ctx, "t1")
		if err != nil || len(rows) != 1 || rows[0].Kind != model.TelemetryHookProgress || rows[0].Beats != 1 {
			t.Errorf("telemetry = %+v, %v; want one hook heartbeat", rows, err)
		}
	})

	t.Run("AW-22_stop_without_result_is_refused", func(t *testing.T) {
		e := newReportEnv(t, true)
		ans, err := e.client(t, "r2", runToken).Hook(ctx, faninmcp.Hook{Event: faninmcp.HookStop})
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(faninmcp.HookAnswer{Block: true, Reason: faninmcp.NoResultReason}, ans); diff != "" {
			t.Errorf("answer (-want +got):\n%s", diff)
		}
	})

	cases := []struct {
		name   string
		run    string
		token  string
		hook   faninmcp.Hook
		status int
		code   string
	}{
		{"AW-21_token_of_an_older_run_is_refused", "r2", oldRunToken, faninmcp.Hook{Event: faninmcp.HookTool},
			http.StatusUnauthorized, wire.CodeUnauthorized},
		{"AW-21_older_run_is_refused", "r1", oldRunToken, faninmcp.Hook{Event: faninmcp.HookStop},
			http.StatusConflict, wire.CodeConflict},
		{"AW-21_unknown_event_is_refused", "r2", runToken, faninmcp.Hook{Event: "pre"},
			http.StatusBadRequest, wire.CodeBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newReportEnv(t, true)
			_, err := e.client(t, tc.run, tc.token).Hook(ctx, tc.hook)
			wantWorkerError(t, err, tc.status, tc.code)
			if got := e.reported(t); len(got) != 0 {
				t.Errorf("events = %v, want none", got)
			}
		})
	}
}
