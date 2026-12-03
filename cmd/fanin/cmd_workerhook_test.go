package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Hook inputs as Claude Code sends them, taken from the hook spike (docs/dev/spec/worker-contract.md).
const (
	toolInput      = `{"session_id":"s","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls"}}`
	stopInput      = `{"session_id":"s","hook_event_name":"Stop","stop_hook_active":false}`
	stopAgainInput = `{"session_id":"s","hook_event_name":"Stop","stop_hook_active":true}`
	endInput       = `{"session_id":"s","hook_event_name":"SessionEnd","reason":"other"}`
)

// hookDaemon is a fake fanind that refuses a stop until the run has a result.
type hookDaemon struct {
	url      string
	status   int
	reported bool
	// deny makes the daemon refuse a guarded command with this reason.
	deny  string
	auth  []string
	hooks []faninmcp.Hook
}

func newHookDaemon(t *testing.T, status int) *hookDaemon {
	t.Helper()
	d := &hookDaemon{status: status}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != faninmcp.HookPath("r1") {
			t.Errorf("path = %s, want %s", r.URL.Path, faninmcp.HookPath("r1"))
		}
		var h faninmcp.Hook
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
			t.Errorf("decode the body: %v", err)
		}
		d.auth, d.hooks = append(d.auth, r.Header.Get("Authorization")), append(d.hooks, h)
		w.WriteHeader(d.status)
		ans := faninmcp.HookAnswer{}
		if h.Event == faninmcp.HookStop && !d.reported && !h.Active {
			ans = faninmcp.HookAnswer{Block: true, Reason: faninmcp.NoResultReason}
		}
		if h.Event == faninmcp.HookGuard && d.deny != "" {
			ans = faninmcp.HookAnswer{Deny: true, Reason: d.deny}
		}
		if err := json.NewEncoder(w).Encode(ans); err != nil {
			t.Errorf("encode the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	d.url = srv.URL
	return d
}

func (d *hookDaemon) mcpConfig(t *testing.T) string {
	t.Helper()
	return (&usageDaemon{url: d.url}).mcpConfig(t)
}

// fakeAgent runs fanin worker-hook the way Claude Code runs a hook command: the input on stdin, the decision read
// from stdout.
func fakeAgent(t *testing.T, cfg string, event faninmcp.HookEvent, input string) (int, string, string) {
	t.Helper()
	return runArgsIn(t, input, "worker-hook", string(event), cfg)
}

// AW-21: every tool call sends a heartbeat with the run token and prints nothing, so it costs no tokens.
func TestWorkerHookHeartbeat(t *testing.T) {
	d := newHookDaemon(t, http.StatusOK)
	cfg := d.mcpConfig(t)
	for range 3 {
		if code, out, stderr := fakeAgent(t, cfg, faninmcp.HookTool, toolInput); code != cli.ExitOK || out != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q; want exit 0 and no output", code, out, stderr)
		}
	}
	want := []faninmcp.Hook{{Event: faninmcp.HookTool}, {Event: faninmcp.HookTool}, {Event: faninmcp.HookTool}}
	if diff := cmp.Diff(want, d.hooks); diff != "" {
		t.Errorf("hooks (-want +got):\n%s", diff)
	}
	for _, a := range d.auth {
		if a != "Bearer "+reportToken {
			t.Errorf("auth = %q, want the run token", a)
		}
	}
}

// AW-22: a stop without a result is refused once with Claude Code's block decision; the stop that follows ends the
// session, and the session end is sent with its reason.
func TestWorkerHookStopWithoutResult(t *testing.T) {
	d := newHookDaemon(t, http.StatusOK)
	cfg := d.mcpConfig(t)
	code, out, stderr := fakeAgent(t, cfg, faninmcp.HookStop, stopInput)
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	var dec faninmcp.HookDecision
	if err := json.Unmarshal([]byte(out), &dec); err != nil {
		t.Fatalf("stdout %q is no decision: %v", out, err)
	}
	if dec.Decision != faninmcp.HookDecisionBlock || !strings.Contains(dec.Reason, "fanin_report") {
		t.Errorf("decision = %+v, want block naming fanin_report", dec)
	}
	if code, out, _ := fakeAgent(t, cfg, faninmcp.HookStop, stopAgainInput); code != cli.ExitOK || out != "" {
		t.Errorf("second stop: exit %d, stdout %q; want exit 0 and no decision", code, out)
	}
	if code, out, _ := fakeAgent(t, cfg, faninmcp.HookEnd, endInput); code != cli.ExitOK || out != "" {
		t.Errorf("session end: exit %d, stdout %q; want exit 0 and no output", code, out)
	}
	want := []faninmcp.Hook{{Event: faninmcp.HookStop}, {Event: faninmcp.HookStop, Active: true},
		{Event: faninmcp.HookEnd, Reason: "other"}}
	if diff := cmp.Diff(want, d.hooks); diff != "" {
		t.Errorf("hooks (-want +got):\n%s", diff)
	}
}

// AW-22: a stop of a run that reported is let through.
func TestWorkerHookStopWithResult(t *testing.T) {
	d := newHookDaemon(t, http.StatusOK)
	d.reported = true
	if code, out, stderr := fakeAgent(t, d.mcpConfig(t), faninmcp.HookStop, stopInput); code != cli.ExitOK ||
		out != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want exit 0 and no decision", code, out, stderr)
	}
}

// AW-21, AW-22: a hook that cannot reach fanind or reads a bad input exits 1, never 2: exit 2 would block the tool
// call or the stop. It prints no decision and never the token.
func TestWorkerHookFailures(t *testing.T) {
	refused := newHookDaemon(t, http.StatusUnauthorized)
	cfg := refused.mcpConfig(t)
	ok := newHookDaemon(t, http.StatusOK)
	okCfg := ok.mcpConfig(t)
	missing := filepath.Join(t.TempDir(), "none.json")
	cases := []struct {
		name  string
		args  []string
		stdin string
	}{
		{"daemon_refuses_tool", []string{string(faninmcp.HookTool), cfg}, toolInput},
		{"daemon_refuses_stop", []string{string(faninmcp.HookStop), cfg}, stopInput},
		{"input_is_no_json", []string{string(faninmcp.HookTool), okCfg}, "{not json"},
		{"unknown_event", []string{"pre", okCfg}, toolInput},
		{"mcp_config_missing", []string{string(faninmcp.HookTool), missing}, toolInput},
		{"no_arguments", nil, toolInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runArgsIn(t, tc.stdin, append([]string{"worker-hook"}, tc.args...)...)
			if code != cli.ExitError || out != "" {
				t.Errorf("exit %d, stdout %q; want exit %d and no decision", code, out, cli.ExitError)
			}
			if strings.Contains(stderr, reportToken) {
				t.Errorf("stderr carries the token: %q", stderr)
			}
		})
	}
}

// GD-1: a denied push prints Claude Code's PreToolUse denial and the guard input carries the command.
func TestWorkerHookGuardDenies(t *testing.T) {
	d := newHookDaemon(t, http.StatusOK)
	d.deny = "verify fail at step unit"
	in := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push"}}`
	code, out, stderr := fakeAgent(t, d.mcpConfig(t), faninmcp.HookGuard, in)
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	var got faninmcp.HookSpecificOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout %q is no decision: %v", out, err)
	}
	if got.Specific.PermissionDecision != faninmcp.HookPermissionDeny ||
		got.Specific.PermissionDecisionReason != d.deny || got.Specific.HookEventName != faninmcp.HookNamePreTool {
		t.Errorf("output = %+v, want a PreToolUse denial with the reason", got)
	}
	if diff := cmp.Diff([]faninmcp.Hook{{Event: faninmcp.HookGuard, Command: "git push"}}, d.hooks); diff != "" {
		t.Errorf("hooks (-want +got):\n%s", diff)
	}
}

// GD-1: a guard that cannot reach fanind denies the command, fail closed, and still exits 0.
func TestWorkerHookGuardFailsClosed(t *testing.T) {
	refused := newHookDaemon(t, http.StatusUnauthorized)
	in := `{"tool_name":"Bash","tool_input":{"command":"git push"}}`
	code, out, _ := fakeAgent(t, refused.mcpConfig(t), faninmcp.HookGuard, in)
	if code != cli.ExitOK || !strings.Contains(out, faninmcp.HookPermissionDeny) {
		t.Errorf("exit %d, stdout %q; want exit 0 and a denial", code, out)
	}
}
