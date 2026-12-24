package queuemcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
)

const (
	queueToken = "queue-secret"
	projAlpha  = "alpha"
	argProject = "project"
	argTask    = "task"
)

// daemon records each request and answers POST /api/v1/tasks like the real route: unknown project 422, bad after 422.
type daemon struct {
	mu    sync.Mutex
	auth  []string
	paths []string
	body  []wire.TaskRequest
}

func (d *daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req wire.TaskRequest
	_ = json.Unmarshal(raw, &req)
	d.mu.Lock()
	d.auth = append(d.auth, r.Header.Get("Authorization"))
	d.paths = append(d.paths, r.Method+" "+r.URL.Path)
	d.body = append(d.body, req)
	d.mu.Unlock()
	fail := func(status int, code, msg string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(wire.ErrorBody{Error: wire.Error{Code: code, Message: msg}})
	}
	switch {
	case r.URL.Path != "/api/v1/tasks" || r.Method != http.MethodPost:
		fail(http.StatusNotFound, wire.CodeNotFound, "no such route")
	case r.Header.Get("Authorization") != "Bearer "+queueToken:
		fail(http.StatusUnauthorized, "unauthorized", "the queue token is missing or wrong")
	case req.Project != projAlpha:
		fail(http.StatusUnprocessableEntity, "unknown_project", "unknown project "+req.Project+"; known: "+projAlpha)
	case len(req.After) > 0 && req.After[0] == "nope":
		fail(http.StatusUnprocessableEntity, "unknown_task", "after: no task nope; list the open tasks with fanin task list")
	default:
		_ = json.NewEncoder(w).Encode(wire.Task{ID: "a9", Project: req.Project, Priority: req.Priority})
	}
}

func connect(t *testing.T, a Adder, url string) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := New(a, url, "test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolTaskAdd, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func names(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tool := range res.Tools {
		out = append(out, tool.Name)
	}
	return out
}

// see SCENARIOS OA-85.
func TestOA85RegistryListsTaskAddOnlyWithAQueueClient(t *testing.T) {
	d := &daemon{}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	if got := names(t, connect(t, client.New(srv.URL, queueToken, nil), srv.URL)); !cmp.Equal(got, []string{ToolTaskAdd}) {
		t.Errorf("tools with a queue client = %v, want only %s", got, ToolTaskAdd)
	}
	if got := names(t, connect(t, nil, srv.URL)); len(got) != 0 {
		t.Errorf("tools without a queue client = %v, want none", got)
	}
}

// see SCENARIOS OA-85.
func TestOA85TaskAddAnnotationsAndUnknownArguments(t *testing.T) {
	d := &daemon{}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, queueToken, nil), srv.URL)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(res.Tools) != 1 {
		t.Fatalf("tools %v, err %v", res, err)
	}
	a := res.Tools[0].Annotations
	if a == nil || a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("annotations %+v; want a closed-world write tool", a)
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolTaskAdd,
		Arguments: map[string]any{argProject: projAlpha, argTask: "x", "owner_token": "y"}}); err == nil {
		t.Error("unknown argument accepted; want -32602")
	}
	if len(d.paths) != 0 {
		t.Errorf("daemon saw %v; want no request", d.paths)
	}
}

// see SCENARIOS OA-86.
func TestOA86RequestCarriesTheQueueTokenAndTheBody(t *testing.T) {
	d := &daemon{}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, queueToken, nil), srv.URL)
	text, isErr := call(t, cs, map[string]any{argProject: projAlpha, argTask: "fix it", "priority": "high",
		"after": []string{"a1"}, "model": "opus", "allowed_paths": []string{"a/"}})
	if isErr || !strings.Contains(text, `"a9"`) {
		t.Fatalf("isError %v, text %q; want the queued task", isErr, text)
	}
	want := wire.TaskRequest{Project: projAlpha, Task: "fix it", Priority: "high", After: []string{"a1"}, Model: "opus",
		AllowedPaths: []string{"a/"}}
	if diff := cmp.Diff([]wire.TaskRequest{want}, d.body); diff != "" {
		t.Errorf("body (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"Bearer " + queueToken}, d.auth); diff != "" {
		t.Errorf("authorization (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"POST /api/v1/tasks"}, d.paths); diff != "" {
		t.Errorf("routes (-want +got):\n%s", diff)
	}
	if _, isErr := call(t, cs, map[string]any{argProject: projAlpha, "analyze": "why?"}); isErr || d.body[1].Analyze != "why?" {
		t.Errorf("analyze shape: isError %v, body %+v", isErr, d.body[1])
	}
	if _, isErr := call(t, cs, map[string]any{argProject: projAlpha, "plan": "ship it"}); isErr || d.body[2].Plan != "ship it" {
		t.Errorf("plan shape: isError %v, body %+v", isErr, d.body[2])
	}
}

// see SCENARIOS OA-87.
func TestOA87FailurePathsAreClearToolErrors(t *testing.T) {
	d := &daemon{}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	cases := []struct {
		name   string
		client Adder
		url    string
		args   map[string]any
		want   string
		sent   int
	}{
		{"missing project is refused before any call", client.New(srv.URL, queueToken, nil), srv.URL,
			map[string]any{argTask: "x"}, `missing properties: ["project"]`, 0},
		{"missing text is refused before any call", client.New(srv.URL, queueToken, nil), srv.URL,
			map[string]any{argProject: projAlpha}, "needs project and one of task, analyze or plan", 0},
		{"more than one shape is refused before any call", client.New(srv.URL, queueToken, nil), srv.URL,
			map[string]any{argProject: projAlpha, argTask: "x", "plan": "y"}, "only one of task, analyze or plan", 0},
		{"unknown project names the known ones", client.New(srv.URL, queueToken, nil), srv.URL,
			map[string]any{argProject: "ghost", argTask: "x"}, "known: alpha", 1},
		{"bad after id names the id", client.New(srv.URL, queueToken, nil), srv.URL,
			map[string]any{argProject: projAlpha, argTask: "x", "after": []string{"nope"}}, "no task nope", 1},
		{"a wrong queue token is the daemon's 401", client.New(srv.URL, "wrong", nil), srv.URL,
			map[string]any{argProject: projAlpha, argTask: "x"}, "queue token", 1},
		{"an unreachable daemon names the URL and the fix", client.New("http://127.0.0.1:1", queueToken, nil), "http://127.0.0.1:1",
			map[string]any{argProject: projAlpha, argTask: "x"}, "cannot reach fanind at http://127.0.0.1:1", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d.mu.Lock()
			d.paths = nil
			d.mu.Unlock()
			text, isErr := call(t, connect(t, tc.client, tc.url), tc.args)
			if !isErr || !strings.Contains(text, tc.want) || len(d.paths) != tc.sent {
				t.Errorf("isError %v, text %q, sent %d; want an error with %q, sent %d", isErr, text, len(d.paths), tc.want, tc.sent)
			}
		})
	}
}
