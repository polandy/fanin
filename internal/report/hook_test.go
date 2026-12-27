package report

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// kinds lists the kinds of e's telemetry rows of task t1.
func (e *env) kinds(t *testing.T) []model.TelemetryKind {
	t.Helper()
	rows, err := e.st.TaskBeats(context.Background(), "t1")
	if err != nil {
		t.Fatalf("TaskBeats: %v", err)
	}
	var out []model.TelemetryKind
	for _, r := range rows {
		for range r.Beats {
			out = append(out, r.Kind)
		}
	}
	return out
}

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
		want := []model.TelemetryKind{model.TelemetryHookProgress, model.TelemetryHookProgress}
		if diff := cmp.Diff(want, e.kinds(t)); diff != "" {
			t.Errorf("telemetry (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-15_heartbeat_writes_telemetry_no_event_and_no_change", func(t *testing.T) {
		e := newEnv(t)
		e.hook(t, faninmcp.Hook{Event: faninmcp.HookTool})
		changed := e.st.Changed()
		e.clk.Advance(HookEvery)
		e.hook(t, faninmcp.Hook{Event: faninmcp.HookTool})
		e.clk.Advance(HookEvery / 2)
		e.hook(t, faninmcp.Hook{Event: faninmcp.HookTool})
		select {
		case <-changed:
			t.Error("a heartbeat signalled a store change, which wakes the scheduler and the SSE stream")
		default:
		}
		if got := e.events(t, model.EventProgress); len(got) != 0 {
			t.Errorf("progress events = %+v, want none", got)
		}
		if got := e.kinds(t); len(got) != 2 {
			t.Errorf("telemetry = %v, want two hook heartbeats", got)
		}
	})

	t.Run("OB-15_heartbeat_of_a_stalled_run_moves_it_back_with_a_run_state_event", func(t *testing.T) {
		e := newEnv(t)
		e.stall(t)
		e.hook(t, faninmcp.Hook{Event: faninmcp.HookTool})
		if got := e.events(t, model.EventProgress); len(got) != 0 {
			t.Errorf("progress events = %+v, want none", got)
		}
		if got := e.unstalls(t); len(got) != 1 {
			t.Errorf("un-stall events = %+v, want one", got)
		}
		if diff := cmp.Diff([]model.TelemetryKind{model.TelemetryHookProgress}, e.kinds(t)); diff != "" {
			t.Errorf("telemetry (-want +got):\n%s", diff)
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
		if p, ok := e.record(t); !ok || p.Note != model.ProgressStopRefused || p.Notes != 1 {
			t.Errorf("record = %+v (%t), want one refused stop", p, ok)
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
				if got := len(e.events(t, model.EventProgress)) + len(e.events(t, model.EventWorkerStopped)) +
					len(e.kinds(t)); got != 0 {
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

// fakeGuard answers the guard events with fixed answers and counts its stop checks.
type fakeGuard struct {
	cmd   faninmcp.HookAnswer
	stop  string
	stops int
	got   string
}

func (f *fakeGuard) Command(_ context.Context, _ model.RunID, _, command string) (faninmcp.HookAnswer, error) {
	f.got = command
	return f.cmd, nil
}

func (f *fakeGuard) Start(context.Context, model.RunID, string) (faninmcp.HookAnswer, error) {
	return faninmcp.HookAnswer{Context: "ctx"}, nil
}

func (f *fakeGuard) Stop(context.Context, model.RunID, string) (string, error) {
	f.stops++
	return f.stop, nil
}

func TestHookGuard(t *testing.T) {
	t.Run("GD-1_guard_event_goes_to_the_guard", func(t *testing.T) {
		e := newEnv(t)
		g := &fakeGuard{cmd: faninmcp.HookAnswer{Deny: true, Reason: "red"}}
		e.svc.UseGuard(g)
		ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookGuard, Command: pushCmd})
		if !ans.Deny || ans.Reason != "red" || g.got != pushCmd {
			t.Errorf("answer = %+v for command %q, want the guard's denial", ans, g.got)
		}
	})

	t.Run("GD-1_guard_event_without_a_guard_passes_but_checks_the_token", func(t *testing.T) {
		e := newEnv(t)
		if ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookGuard, Command: pushCmd}); ans.Deny {
			t.Errorf("answer = %+v, want no denial", ans)
		}
		if _, err := e.svc.Hook(context.Background(), "r2", "wrong", faninmcp.Hook{Event: faninmcp.HookStart}); !errors.Is(err, ErrToken) {
			t.Errorf("start with a wrong token = %v, want ErrToken", err)
		}
	})

	t.Run("GD-5_start_event_carries_the_guard_context", func(t *testing.T) {
		e := newEnv(t)
		e.svc.UseGuard(&fakeGuard{})
		if ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookStart}); ans.Context != "ctx" {
			t.Errorf("answer = %+v, want the guard's context", ans)
		}
	})

	t.Run("GD-2_reported_run_with_unmet_stop_conditions_is_blocked_once", func(t *testing.T) {
		e := newEnv(t)
		g := &fakeGuard{stop: "dirty tree"}
		e.svc.UseGuard(g)
		if err := e.svc.Report(context.Background(), "r2", curToken, model.Result{Kind: model.ResultDonePR, PR: 3}); err != nil {
			t.Fatal(err)
		}
		ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookStop})
		if !ans.Block || ans.Reason != "dirty tree" {
			t.Fatalf("first stop = %+v, want a block with the guard's reason", ans)
		}
		if ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookStop, Active: true}); ans.Block || g.stops != 1 {
			t.Errorf("stop after the refusal = %+v after %d checks, want it let through unchecked", ans, g.stops)
		}
		if p, ok := e.record(t); !ok || p.Note != model.ProgressStopRefused || p.Notes != 1 {
			t.Errorf("record = %+v (%t), want one refused stop", p, ok)
		}
	})

	t.Run("GD-2_reported_run_with_met_conditions_stops", func(t *testing.T) {
		e := newEnv(t)
		e.svc.UseGuard(&fakeGuard{})
		if err := e.svc.Report(context.Background(), "r2", curToken, model.Result{Kind: model.ResultDonePR, PR: 3}); err != nil {
			t.Fatal(err)
		}
		if ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookStop}); ans.Block {
			t.Errorf("answer = %+v, want the stop let through", ans)
		}
		if diff := cmp.Diff([]string{model.StopReported}, e.details(t, model.EventWorkerStopped)); diff != "" {
			t.Errorf("stopped (-want +got):\n%s", diff)
		}
	})
}

// pushCmd is the command the guard tests send.
const pushCmd = "git push"

type fakePermissions struct {
	got faninmcp.Hook
	ans faninmcp.HookAnswer
}

func (f *fakePermissions) Decide(_ context.Context, _ model.RunID, _ string, h faninmcp.Hook) (faninmcp.HookAnswer, error) {
	f.got = h
	return f.ans, nil
}

func TestHookPermission(t *testing.T) {
	t.Run("PM-4_permission_event_goes_to_the_permission_service", func(t *testing.T) {
		e := newEnv(t)
		p := &fakePermissions{ans: faninmcp.HookAnswer{Allow: true}}
		e.svc.UsePermissions(p)
		h := faninmcp.Hook{Event: faninmcp.HookPermission, Tool: "Bash", Input: "git status"}
		if ans := e.hook(t, h); !ans.Allow || p.got != h {
			t.Errorf("answer = %+v, service got %+v; want Allow for %+v", ans, p.got, h)
		}
	})
	t.Run("PM-20_unasked_event_goes_to_the_permission_service", func(t *testing.T) {
		e := newEnv(t)
		p := &fakePermissions{ans: faninmcp.HookAnswer{Deny: true, Reason: "no"}}
		e.svc.UsePermissions(p)
		h := faninmcp.Hook{Event: faninmcp.HookUnasked, Tool: "Bash", Input: "make deploy"}
		if ans := e.hook(t, h); !ans.Deny || p.got != h {
			t.Errorf("answer = %+v, service got %+v; want Deny for %+v", ans, p.got, h)
		}
		if got := e.details(t, model.EventProgress); len(got) != 0 {
			t.Errorf("progress = %q, want no heartbeat from an unasked call", got)
		}
	})
	t.Run("PM-20_without_a_permission_service_claude_decides", func(t *testing.T) {
		e := newEnv(t)
		ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookUnasked, Tool: "Bash", Input: "make deploy"})
		if ans != (faninmcp.HookAnswer{}) {
			t.Errorf("answer = %+v, want none", ans)
		}
	})
	t.Run("PM-4_without_a_permission_service_the_dialog_stays", func(t *testing.T) {
		e := newEnv(t)
		ans := e.hook(t, faninmcp.Hook{Event: faninmcp.HookPermission, Tool: "Bash", Input: "git status"})
		if ans != (faninmcp.HookAnswer{}) {
			t.Errorf("answer = %+v, want none", ans)
		}
		if got := e.details(t, model.EventProgress); len(got) != 0 {
			t.Errorf("progress = %q, want no heartbeat from a permission prompt", got)
		}
	})
}
