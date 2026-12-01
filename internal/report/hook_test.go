package report

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// details lists the details of e's events of typ.
func (e *env) details(t *testing.T, typ model.EventType) []string {
	t.Helper()
	var out []string
	for _, ev := range e.events(t, typ) {
		out = append(out, ev.Detail)
	}
	return out
}

func (e *env) hook(t *testing.T, h faninmcp.Hook) faninmcp.HookAnswer {
	t.Helper()
	ans, err := e.svc.Hook(context.Background(), "r2", curToken, h)
	if err != nil {
		t.Fatalf("Hook(%+v): %v", h, err)
	}
	return ans
}

func TestHook(t *testing.T) {
	t.Run("AW-21_tool_calls_record_one_heartbeat_per_interval", func(t *testing.T) {
		e := newEnv(t)
		tool := faninmcp.Hook{Event: faninmcp.HookTool}
		e.hook(t, tool)
		e.clk.Advance(HookEvery / 2)
		e.hook(t, tool)
		e.clk.Advance(HookEvery / 2)
		if ans := e.hook(t, tool); ans.Block {
			t.Errorf("answer = %+v, want no block", ans)
		}
		if diff := cmp.Diff([]string{model.ProgressHook, model.ProgressHook}, e.details(t, model.EventProgress)); diff != "" {
			t.Errorf("progress (-want +got):\n%s", diff)
		}
	})

	t.Run("AW-22_stop_without_result_is_refused_once", func(t *testing.T) {
		e := newEnv(t)
		ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookStop})
		if !ans.Block || ans.Reason != faninmcp.NoResultReason {
			t.Errorf("first stop = %+v, want a block with the no-result reason", ans)
		}
		if ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookStop, Active: true}); ans.Block {
			t.Errorf("stop after the refusal = %+v, want it let through", ans)
		}
		e.hook(t, faninmcp.Hook{Event: faninmcp.HookEnd, Reason: "other"})
		if diff := cmp.Diff([]string{model.ProgressStopRefused}, e.details(t, model.EventProgress)); diff != "" {
			t.Errorf("progress (-want +got):\n%s", diff)
		}
		want := []string{model.StopNoResult, model.StopSessionEnd + "other"}
		if diff := cmp.Diff(want, e.details(t, model.EventWorkerStopped)); diff != "" {
			t.Errorf("worker_stopped (-want +got):\n%s", diff)
		}
	})

	t.Run("AW-22_stop_with_result_is_let_through", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(context.Background(), "r2", curToken, model.Result{Kind: model.ResultDonePR,
			PR: 7}); err != nil {
			t.Fatal(err)
		}
		if ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookStop}); ans.Block {
			t.Errorf("stop = %+v, want it let through", ans)
		}
		if diff := cmp.Diff([]string{model.StopReported}, e.details(t, model.EventWorkerStopped)); diff != "" {
			t.Errorf("worker_stopped (-want +got):\n%s", diff)
		}
	})

	t.Run("AW-21_refused_signals_record_nothing", func(t *testing.T) {
		cases := []struct {
			name  string
			run   model.RunID
			token string
			hook  faninmcp.Hook
			want  error
		}{
			{"wrong_token", "r2", oldToken, faninmcp.Hook{Event: faninmcp.HookTool}, ErrToken},
			{"older_run", "r1", oldToken, faninmcp.Hook{Event: faninmcp.HookStop}, ErrStaleRun},
			{"unknown_event", "r2", curToken, faninmcp.Hook{Event: "pre"}, model.ErrUnknownValue},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				e := newEnv(t)
				_, err := e.svc.Hook(context.Background(), tc.run, tc.token, tc.hook)
				if !errors.Is(err, tc.want) {
					t.Fatalf("Hook = %v, want %v", err, tc.want)
				}
				if got := len(e.events(t, model.EventProgress)) + len(e.events(t, model.EventWorkerStopped)); got != 0 {
					t.Errorf("%d events recorded, want none", got)
				}
			})
		}
	})

	t.Run("AW-21_wrong_token_is_refused_inside_the_interval", func(t *testing.T) {
		e := newEnv(t)
		e.hook(t, faninmcp.Hook{Event: faninmcp.HookTool})
		_, err := e.svc.Hook(context.Background(), "r2", oldToken, faninmcp.Hook{Event: faninmcp.HookTool})
		if !errors.Is(err, ErrToken) {
			t.Errorf("Hook = %v, want ErrToken", err)
		}
	})
}
