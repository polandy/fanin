package apimcp

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const (
	argTask     = "task"
	argProject  = "project"
	projAlpha   = "alpha"
	stateQueued = string(model.TaskQueued)
	evQueued    = "task_queued"
)

// fixtures serves one fixed answer per read route and records the authorization header and query of each call.
type fixtures struct {
	mu     sync.Mutex
	auth   []string
	querys []string
}

func (f *fixtures) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.querys = append(f.querys, r.URL.Path+"?"+r.URL.RawQuery)
	f.mu.Unlock()
	var v any
	switch r.URL.Path {
	case "/api/v1/snapshot":
		v = wire.Snapshot{Projects: []string{projAlpha}, Tasks: []wire.Task{{ID: "a1", Project: projAlpha, State: stateQueued}},
			Hosts: []wire.Host{{Name: "box", Capacity: 2, Reachable: true}}, LastSeq: 7}
	case "/api/v1/tasks":
		v = wire.Tasks{Tasks: []wire.Task{{ID: "a1", Project: projAlpha, State: stateQueued}}}
	case "/api/v1/tasks/a1":
		v = wire.TaskDetail{Task: wire.Task{ID: "a1", Project: projAlpha}, Runs: []wire.Run{{ID: "r1", TaskID: "a1", Number: 1}}}
	case "/api/v1/tasks/a1/runs":
		v = wire.Runs{Runs: []wire.Run{{ID: "r1", TaskID: "a1", Number: 1}}}
	case "/api/v1/runs/r1":
		v = wire.Run{ID: "r1", TaskID: "a1", Number: 1}
	case "/api/v1/events/log":
		v = wire.EventLog{Events: []wire.Event{{Seq: 3, Type: evQueued, TaskID: "a1"}}, NextCursor: "3", Limit: 1}
	case "/api/v1/questions":
		v = wire.Questions{Questions: []wire.Question{{ID: "q1", TaskID: "a1", Project: projAlpha, Question: "Proceed?"}}}
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(wire.ErrorBody{Error: wire.Error{Code: wire.CodeNotFound,
			Message: "no such route; GET /api/v1/tasks lists them"}})
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func connect(t *testing.T, r Reader, url string) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := New(r, url, "test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func call(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", tool, err)
	}
	return res
}

func pretty(t *testing.T, v any) string {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// see SCENARIOS OA-81. TestOA81DefaultToolListIsReadOnlyGolden pins the schemas and checks no tool can change state.
func TestOA81DefaultToolListIsReadOnlyGolden(t *testing.T) {
	cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	for _, tool := range res.Tools {
		a := tool.Annotations
		if !strings.HasPrefix(tool.Name, "fanin_") || a == nil || !a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("tool %s annotations %+v; want fanin_ prefix, readOnlyHint and a closed world", tool.Name, a)
		}
	}
	got, err := json.MarshalIndent(res.Tools, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "tools.golden.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden: %v; run go test ./internal/apimcp -update", err)
	}
	if string(got) != string(want) {
		t.Errorf("tool schemas differ from %s; run go test ./internal/apimcp -update and review the diff\ngot:\n%s", path, got)
	}
}

// see SCENARIOS OA-82. TestOA82EveryToolMatchesTheClientOnTheSameFixtures compares each tool's text with the client call's JSON.
func TestOA82EveryToolMatchesTheClientOnTheSameFixtures(t *testing.T) {
	fx := &fixtures{}
	srv := httptest.NewServer(fx)
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, "", nil)
	cs := connect(t, c, srv.URL)
	ctx := context.Background()
	snap, _ := c.Snapshot(ctx)
	tasks, _ := c.OpenTasks(ctx, client.OpenTasksQuery{Project: projAlpha, Status: stateQueued, Limit: 5})
	detail, _ := c.Task(ctx, "a1")
	runs, _ := c.TaskRuns(ctx, "a1")
	run, _ := c.Run(ctx, "r1")
	events, _ := c.EventLog(ctx, client.EventLogQuery{After: "2", Type: evQueued, Task: "a1", Project: projAlpha, Limit: 1})
	qs, _ := c.QuestionsFor(ctx, projAlpha, "a1")
	cases := []struct {
		tool string
		args map[string]any
		want any
	}{
		{ToolStatus, nil, snap},
		{ToolTasks, map[string]any{argProject: projAlpha, "status": stateQueued, "limit": 5}, tasks},
		{ToolTask, map[string]any{argTask: "a1"}, detail},
		{ToolRuns, map[string]any{argTask: "a1"}, runs},
		{ToolRuns, map[string]any{"run": "r1"}, run},
		{ToolEvents, map[string]any{"after": "2", "type": evQueued, argTask: "a1", argProject: projAlpha, "limit": 1}, events},
		{ToolQuestions, map[string]any{argProject: projAlpha, argTask: "a1"}, qs},
		{ToolHosts, nil, snap.Hosts},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			res := call(t, cs, tc.tool, tc.args)
			if res.IsError {
				t.Fatalf("tool error %q", text(res))
			}
			if diff := cmp.Diff(pretty(t, tc.want), text(res)); diff != "" {
				t.Errorf("tool differs from the client result (-client +tool):\n%s", diff)
			}
		})
	}
	fx.mu.Lock()
	defer fx.mu.Unlock()
	for i, a := range fx.auth {
		if a != "" {
			t.Errorf("call %s sent Authorization %q; the read server holds no token", fx.querys[i], a)
		}
	}
}

func TestOA82HostsAreAnEmptyListWithoutAFleet(t *testing.T) {
	cs := connect(t, fakeReader{}, "http://x")
	if res := call(t, cs, ToolHosts, nil); res.IsError || text(res) != "[]" {
		t.Errorf("isError %v text %q; want []", res.IsError, text(res))
	}
}

// fakeReader answers every read with its zero value.
type fakeReader struct{ Reader }

func (fakeReader) Snapshot(context.Context) (wire.Snapshot, error) { return wire.Snapshot{}, nil }

// see SCENARIOS OA-83.
func TestOA83FailuresAreToolErrorsWithTheFix(t *testing.T) {
	fx := &fixtures{}
	srv := httptest.NewServer(fx)
	url := srv.URL
	t.Run("api error carries status code and message", func(t *testing.T) {
		defer srv.Close()
		cs := connect(t, client.New(url, "", nil), url)
		res := call(t, cs, ToolTask, map[string]any{argTask: "nope"})
		got := text(res)
		if !res.IsError || !strings.Contains(got, "404") || !strings.Contains(got, "not_found") || !strings.Contains(got, "no such route") {
			t.Errorf("isError %v text %q; want status, code and message", res.IsError, got)
		}
	})
	t.Run("connection failure names the daemon URL and the fix", func(t *testing.T) {
		cs := connect(t, client.New(url, "", nil), url)
		for tool, args := range map[string]map[string]any{
			ToolStatus: nil, ToolTasks: nil, ToolTask: {argTask: "a1"}, ToolRuns: {argTask: "a1"}, ToolEvents: nil,
			ToolQuestions: nil, ToolHosts: nil,
		} {
			res := call(t, cs, tool, args)
			if got := text(res); !res.IsError || !strings.Contains(got, "cannot reach fanind at "+url) || !strings.Contains(got, "FANIN_URL") {
				t.Errorf("%s: isError %v text %q; want the daemon URL and the fix", tool, res.IsError, got)
			}
		}
	})
	t.Run("missing arguments are refused before a call", func(t *testing.T) {
		cs := connect(t, fakeReader{}, url)
		for _, tc := range []struct {
			tool string
			args map[string]any
		}{
			{ToolTask, map[string]any{argTask: ""}},
			{ToolRuns, map[string]any{}},
			{ToolRuns, map[string]any{argTask: "a1", "run": "r1"}},
		} {
			if res := call(t, cs, tc.tool, tc.args); !res.IsError || !strings.Contains(text(res), "pass") {
				t.Errorf("%s %v: isError %v text %q; want a refusal", tc.tool, tc.args, res.IsError, text(res))
			}
		}
	})
}

// see SCENARIOS OA-81.
func TestOA81UnknownArgumentsAreRefused(t *testing.T) {
	cs := connect(t, fakeReader{}, "http://x")
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolTasks, Arguments: map[string]any{"bogus": 1}}); err == nil ||
		!strings.Contains(err.Error(), "bogus") {
		t.Errorf("err %v; want -32602 naming bogus", err)
	}
}
