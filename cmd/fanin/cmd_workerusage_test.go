package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const statusJSON = `{"session_id":"s","context_window":{"total_input_tokens":15500,"total_output_tokens":1200,
	"context_window_size":200000,"used_percentage":8}}`

func runArgsIn(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var o, e bytes.Buffer
	code := run(context.Background(), defaultRegistry, args, mapEnv(map[string]string{}),
		cli.Output{In: strings.NewReader(stdin), Out: &o, Err: &e})
	return code, o.String(), e.String()
}

type usageDaemon struct {
	url    string
	paths  []string
	auth   string
	bodies []faninmcp.Usage
}

func newUsageDaemon(t *testing.T, status int) *usageDaemon {
	t.Helper()
	d := &usageDaemon{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var u faninmcp.Usage
		if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
			t.Errorf("decode the body: %v", err)
		}
		d.paths, d.auth, d.bodies = append(d.paths, r.URL.Path), r.Header.Get("Authorization"), append(d.bodies, u)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(srv.Close)
	d.url = srv.URL
	return d
}

// mcpConfig writes the run's MCP config as fanind does and returns its path.
func (d *usageDaemon) mcpConfig(t *testing.T) string {
	t.Helper()
	return d.mcpConfigPct(t, "")
}

// mcpConfigPct is mcpConfig with the run's rollover share, unless pct is empty.
func (d *usageDaemon) mcpConfigPct(t *testing.T, pct string) string {
	t.Helper()
	env := map[string]string{faninmcp.EnvURL: d.url, faninmcp.EnvRunID: "r1", faninmcp.EnvRunToken: reportToken}
	if pct != "" {
		env[faninmcp.EnvRolloverPct] = pct
	}
	data, err := json.Marshal(faninmcp.MCPConfig{Servers: map[string]faninmcp.MCPServer{faninmcp.MCPServerName: {
		Command: "fanin", Env: env}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// AW-14: the status line posts the context tokens and share with the run token and prints a short line.
func TestWorkerUsagePostsTheStatus(t *testing.T) {
	d := newUsageDaemon(t, http.StatusOK)
	code, out, stderr := runArgsIn(t, statusJSON, "worker-usage", d.mcpConfig(t))
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if d.auth != "Bearer "+reportToken || len(d.paths) != 1 || d.paths[0] != faninmcp.UsagePath("r1") {
		t.Errorf("requests = %v with %q, want one to %s", d.paths, d.auth, faninmcp.UsagePath("r1"))
	}
	if diff := cmp.Diff([]faninmcp.Usage{{InputTokens: 15500, OutputTokens: 1200, ContextPct: 8}}, d.bodies); diff != "" {
		t.Errorf("bodies (-want +got):\n%s", diff)
	}
	if out != "fanin r1 · context 8%\n" {
		t.Errorf("stdout = %q", out)
	}
}

// AW-14: before the first response there is nothing to count, and nothing is sent.
func TestWorkerUsageEmptyStatusSendsNothing(t *testing.T) {
	d := newUsageDaemon(t, http.StatusOK)
	code, out, stderr := runArgsIn(t, `{"session_id":"s"}`, "worker-usage", d.mcpConfig(t))
	if code != cli.ExitOK || out != "fanin r1 · context 0%\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	if len(d.paths) != 0 {
		t.Errorf("requests = %v, want none", d.paths)
	}
}

// AW-14: a refused post, a broken status, an unreadable MCP config or no config argument exits non-zero and prints
// no line.
func TestWorkerUsageFailures(t *testing.T) {
	refused := newUsageDaemon(t, http.StatusUnauthorized)
	cfg := refused.mcpConfig(t)
	cases := []struct {
		name  string
		args  []string
		stdin string
		code  int
	}{
		{"daemon_refuses", []string{cfg}, statusJSON, cli.ExitError},
		{"status_is_no_json", []string{cfg}, "nope", cli.ExitError},
		{"mcp_config_missing", []string{filepath.Join(t.TempDir(), "none.json")}, statusJSON, cli.ExitError},
		{"no_mcp_config_argument", nil, statusJSON, cli.ExitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runArgsIn(t, tc.stdin, append([]string{"worker-usage"}, tc.args...)...)
			if code != tc.code || out != "" {
				t.Errorf("exit %d, stdout %q; want exit %d and no line", code, out, tc.code)
			}
			if strings.Contains(stderr, reportToken) {
				t.Errorf("stderr carries the token: %q", stderr)
			}
		})
	}
}

// transcriptLine is one assistant call of a Claude Code transcript.
const transcriptLine = `{"type":"assistant","message":{"id":"m1","model":"opus","usage":{"input_tokens":2,` +
	`"cache_creation_input_tokens":300,"cache_read_input_tokens":150000,"output_tokens":40}}}` + "\n"

// statusWith is a status line whose transcript is at path.
func statusWith(path string) string {
	data, _ := json.Marshal(map[string]any{"transcript_path": path, "context_window": map[string]any{
		"total_input_tokens": 150302, "total_output_tokens": 40, "context_window_size": 200000, "used_percentage": 75}})
	return string(data)
}

// OB-8: the status line sends the transcript's calls with their cache split; a call at the run's rollover share is
// late. The budget part stays as the status line reports it.
func TestWorkerUsageSendsTheTranscript(t *testing.T) {
	d := newUsageDaemon(t, http.StatusOK)
	path := filepath.Join(t.TempDir(), "sess.jsonl")
	if err := os.WriteFile(path, []byte(transcriptLine), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runArgsIn(t, statusWith(path), "worker-usage", d.mcpConfigPct(t, "60"))
	if code != cli.ExitOK || out != "fanin r1 · context 75%\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	want := []faninmcp.Usage{{InputTokens: 150302, OutputTokens: 40, ContextPct: 75, Transcript: &faninmcp.Transcript{
		Session: "sess", Groups: []faninmcp.TranscriptGroup{{Model: modelOpus, Calls: 1, LateCalls: 1, Input: 2,
			CacheCreation: 300, CacheRead: 150000, Output: 40}}}}}
	if diff := cmp.Diff(want, d.bodies); diff != "" {
		t.Errorf("bodies (-want +got):\n%s", diff)
	}
}

// OB-8: an unreadable transcript still sends the budget, marked unread, and the status line keeps working.
func TestWorkerUsageUnreadableTranscript(t *testing.T) {
	d := newUsageDaemon(t, http.StatusOK)
	code, _, stderr := runArgsIn(t, statusWith(filepath.Join(t.TempDir(), "none.jsonl")), "worker-usage",
		d.mcpConfig(t))
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if len(d.bodies) != 1 || d.bodies[0].Transcript != nil || d.bodies[0].TranscriptUnread == "" ||
		d.bodies[0].ContextPct != 75 {
		t.Errorf("bodies = %+v, want one with the budget and transcript_unread set", d.bodies)
	}
}
