package ownermcp

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	argTask   = "task"
	argAnswer = "answer"

	argConfirm = "confirm"
	argProject = "project"
	argOps     = "ops"
	argBogus   = "bogus"
	argBy      = "by"
	argReason  = "reason"
	fixIt      = "fix it"

	projectAlpha = "alpha"

	argPriority  = "priority"
	priorityHigh = "high"
	argAfter     = "after"
	argText      = "text"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// connect serves New(c) in memory and returns a connected client session.
func connect(t *testing.T, c *client.Client, url string) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := New(c, url, "test").Connect(ctx, st, nil)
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

func TestToolSchemasGolden(t *testing.T) {
	cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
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
		t.Fatalf("read golden: %v; run go test ./internal/ownermcp -update", err)
	}
	if string(got) != string(want) {
		t.Errorf("tool schemas differ from %s; run go test ./internal/ownermcp -update and review the diff\ngot:\n%s", path, got)
	}
}

func TestOwnerMCPConnectionError(t *testing.T) {
	srv := httptest.NewServer(nil)
	url := srv.URL
	srv.Close()
	cs := connect(t, client.New(url, "tok", nil), url)
	for name, args := range map[string]map[string]any{
		ToolQuestions: {},
		ToolAnswer:    {argTask: "a1", argAnswer: "1"},
		ToolGo:        {argTask: "a1", argConfirm: true},
		ToolCancel:    {argTask: "a1", argConfirm: true},
		ToolTaskAdd:   {argProject: projectAlpha, argTask: fixIt},
		ToolTaskList:  {},
		ToolStatus:    {},
		ToolResume:    {argTask: "a1"},
		ToolRelease:   {argTask: "a2"},
		ToolPriority:  {argTask: "a2", argPriority: priorityHigh},
		ToolSupersede: {argTask: "a1", argBy: "a2"},
		ToolWhy:       {argTask: "a1"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
			if err != nil {
				t.Fatalf("CallTool: %v", err)
			}
			text := resultText(res)
			if !res.IsError || !strings.Contains(text, "cannot reach fanind at "+url) {
				t.Errorf("IsError=%v text=%q; want a tool error naming the daemon URL", res.IsError, text)
			}
		})
	}
}

func TestOwnerMCPMissingArguments(t *testing.T) {
	cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolAnswer,
		Arguments: map[string]any{argTask: "a1", argAnswer: ""}})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if !res.IsError || !strings.Contains(resultText(res), "needs task and answer") {
		t.Errorf("IsError=%v text=%q; want the missing-argument error before any daemon call", res.IsError, resultText(res))
	}
}

func TestOA9AnswerPassesTheQuestionAndRevision(t *testing.T) {
	var got wire.AnswerRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(wire.Ack{Status: wire.StatusOK, Detail: "option 1: yes"})
	}))
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolAnswer,
		Arguments: map[string]any{argTask: "a1", argAnswer: "1", "question_id": "q1", "revision": 3}})
	if err != nil || res.IsError {
		t.Fatalf("CallTool = %v %q", err, resultText(res))
	}
	want := wire.AnswerRequest{Answer: "1", QuestionID: "q1", Revision: 3}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("request body (-want +got):\n%s", d)
	}
}

// see SCENARIOS MG-51
func TestMG51AnswerPassesSendItBackWithItsText(t *testing.T) {
	var got wire.AnswerRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(wire.Ack{Status: wire.StatusOK, Detail: "option 3: Send it back: add the test"}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolAnswer,
		Arguments: map[string]any{argTask: "a1", argAnswer: "3", "text": "add the test", "question_id": "q1"}})
	if err != nil || res.IsError {
		t.Fatalf("CallTool = %v %q", err, resultText(res))
	}
	want := wire.AnswerRequest{Answer: "3", Text: "add the test", QuestionID: "q1"}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("request body (-want +got):\n%s", d)
	}
}

func resultText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestOA11OA12ResumeAndReleasePassTheReason(t *testing.T) {
	for _, tc := range []struct {
		tool, path string
	}{
		{ToolResume, "/api/v1/tasks/a1/resume"},
		{ToolRelease, "/api/v1/tasks/a1/release"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			var (
				got  wire.ReleaseRequest
				path string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(wire.Ack{Status: wire.StatusOK, Detail: "ok"})
			}))
			t.Cleanup(srv.Close)
			cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
			args := map[string]any{argTask: "a1", "reason": "budget raised"}
			if tc.tool == ToolRelease {
				args["drop_after"] = "a0"
			}
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool,
				Arguments: args})
			if err != nil || res.IsError {
				t.Fatalf("CallTool = %v %q", err, resultText(res))
			}
			if path != tc.path || got.Reason != "budget raised" || (tc.tool == ToolRelease) != (got.DropAfter == "a0") || resultText(res) != "a1: ok" {
				t.Errorf("path %q body %+v text %q; want %q with the reason", path, got, resultText(res), tc.path)
			}
		})
	}
	t.Run("a_missing_task_calls_no_daemon", func(t *testing.T) {
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		for _, tool := range []string{ToolResume, ToolRelease} {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool,
				Arguments: map[string]any{argTask: ""}})
			if err != nil || !res.IsError || !strings.Contains(resultText(res), "needs a task") {
				t.Errorf("%s: %v %q; want the missing-argument error", tool, err, resultText(res))
			}
		}
	})
}

func TestOA20PriorityPassesTheTaskAndPriority(t *testing.T) {
	var (
		got  wire.PriorityRequest
		path string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(wire.Ack{Status: wire.StatusOK, Detail: "priority high"})
	}))
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolPriority,
		Arguments: map[string]any{argTask: "a1", argPriority: priorityHigh}})
	if err != nil || res.IsError {
		t.Fatalf("CallTool = %v %q", err, resultText(res))
	}
	if path != "/api/v1/tasks/a1/priority" || got.Priority != priorityHigh || resultText(res) != "a1: priority high" {
		t.Errorf("path %q body %+v text %q", path, got, resultText(res))
	}
	t.Run("a_missing_argument_calls_no_daemon", func(t *testing.T) {
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		for _, args := range []map[string]any{{argTask: "", argPriority: priorityHigh}, {argTask: "a1", argPriority: ""}} {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolPriority, Arguments: args})
			if err != nil || !res.IsError || !strings.Contains(resultText(res), "needs task and priority") {
				t.Errorf("%v: %v %q; want the missing-argument error", args, err, resultText(res))
			}
		}
	})
}

// hints is the expected classification of a tool: read-only, destructive, idempotent.
type hints struct{ readOnly, destructive, idempotent bool }

// OA-27: every owner tool carries a title and the four hints.
func TestOA27OwnerToolsAreClassified(t *testing.T) {
	t.Run("OA-27_every_tool_is_classified", func(t *testing.T) {
		want := map[string]hints{
			ToolQuestions:  {true, false, true},
			ToolStatus:     {true, false, true},
			ToolTaskList:   {true, false, true},
			ToolWhy:        {true, false, true},
			ToolAnswer:     {false, false, false},
			ToolGo:         {false, true, false},
			ToolCancel:     {false, true, false},
			ToolResume:     {false, false, false},
			ToolRelease:    {false, false, true},
			ToolPriority:   {false, false, true},
			ToolTaskAdd:    {false, false, false},
			ToolSupersede:  {false, false, true},
			ToolTaskEdit:   {false, false, true},
			ToolQueueBatch: {false, false, false},
		}
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		res, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		if bad := faninmcp.Unclassified(res.Tools); len(bad) > 0 {
			t.Errorf("tools without a title or the four hints: %v", bad)
		}
		got := map[string]hints{}
		for _, tool := range res.Tools {
			a := tool.Annotations
			got[tool.Name] = hints{a.ReadOnlyHint, *a.DestructiveHint, a.IdempotentHint}
			if *a.OpenWorldHint {
				t.Errorf("%s: openWorldHint true; fanin tools act on the closed fanin world", tool.Name)
			}
		}
		if d := cmp.Diff(want, got, cmp.AllowUnexported(hints{})); d != "" {
			t.Errorf("classification (-want +got); classify a new tool here:\n%s", d)
		}
	})
}

// recorder is a daemon that counts requests and answers each with body.
type recorder struct {
	paths []string
	body  string
}

func (r *recorder) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.paths = append(r.paths, req.Method+" "+req.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(r.body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// OA-28: an unknown argument is -32602 and has no side effect.
func TestOA28UnknownArgumentIsInvalidParamsWithoutSideEffects(t *testing.T) {
	t.Run("OA-28_unknown_argument_is_invalid_params", func(t *testing.T) {
		rec := &recorder{body: `{"status":"ok","detail":"done"}`}
		url := rec.start(t)
		cs := connect(t, client.New(url, "tok", nil), url)
		for _, tool := range []string{ToolQuestions, ToolAnswer, ToolGo, ToolStatus, ToolResume, ToolRelease, ToolPriority,
			ToolTaskAdd, ToolTaskList, ToolCancel, ToolSupersede, ToolTaskEdit, ToolWhy} {
			t.Run(tool, func(t *testing.T) {
				_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool,
					Arguments: map[string]any{argTask: "a1", argBogus: 1, argConfirm: true}})
				var rpcErr *jsonrpc.Error
				if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams || !strings.Contains(rpcErr.Message, `"`+argBogus+`"`) {
					t.Errorf("err = %v; want -32602 naming bogus", err)
				}
			})
		}
		if len(rec.paths) != 0 {
			t.Errorf("daemon got %v; an unknown argument must have no side effect", rec.paths)
		}
	})
}

func TestOA30TaskAddPassesTheRequestAndAnswersTheTask(t *testing.T) {
	var got wire.TaskRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/tasks" {
			http.Error(w, r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(wire.Task{ID: "t9", Project: got.Project})
	}))
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolTaskAdd, Arguments: map[string]any{
		argProject: projectAlpha, argTask: fixIt, "priority": priorityHigh, argAfter: []string{"t1"}, "fix_for": "t1", "replaces": "t0"}})
	if err != nil || res.IsError {
		t.Fatalf("CallTool = %v %q", err, resultText(res))
	}
	want := wire.TaskRequest{Project: projectAlpha, Task: fixIt, Priority: priorityHigh, After: []string{"t1"}, FixFor: "t1", Replaces: "t0"}
	if d := cmp.Diff(want, got); d != "" || !strings.Contains(resultText(res), `"t9"`) {
		t.Errorf("request (-want +got):\n%s\ntext %q; want the queued task t9", d, resultText(res))
	}
	t.Run("missing_arguments_call_no_daemon", func(t *testing.T) {
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		for _, args := range []map[string]any{{argProject: projectAlpha}, {argProject: "", argTask: "x"}} {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolTaskAdd, Arguments: args})
			if err != nil || !res.IsError || !strings.Contains(resultText(res), "needs project and one of") {
				t.Errorf("%v: %v %q; want the missing-argument error", args, err, resultText(res))
			}
		}
	})
}

// see SCENARIOS IN-7
func TestIN7TaskEditSendsOnlyTheGivenFields(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/api/v1/tasks/t1" {
			http.Error(w, r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(wire.EditedTask{Task: wire.Task{ID: "t1"}, Fields: []string{argText, argAfter}})
	}))
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolTaskEdit, Arguments: map[string]any{
		argTask: "t1", argText: fixIt, argAfter: []string{}}})
	if err != nil || res.IsError {
		t.Fatalf("CallTool = %v %q", err, resultText(res))
	}
	want := map[string]any{argTask: fixIt, argAfter: []any{}}
	if d := cmp.Diff(want, got); d != "" || !strings.Contains(resultText(res), `"after"`) {
		t.Errorf("request (-want +got):\n%s\ntext %q; want the changed fields", d, resultText(res))
	}
	t.Run("missing_task_calls_no_daemon", func(t *testing.T) {
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolTaskEdit,
			Arguments: map[string]any{argTask: "", argText: fixIt}})
		if err != nil || !res.IsError || !strings.Contains(resultText(res), "needs task") {
			t.Errorf("%v %q; want the missing-argument error", err, resultText(res))
		}
	})
}

func TestOA30TaskListPassesTheProject(t *testing.T) {
	rec := &recorder{body: `{"tasks":[{"id":"t1","project":"alpha"}]}`}
	url := rec.start(t)
	cs := connect(t, client.New(url, "tok", nil), url)
	for args, want := range map[string]string{projectAlpha: "GET /api/v1/tasks?project=alpha", "": "GET /api/v1/tasks"} {
		rec.paths = nil
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolTaskList,
			Arguments: map[string]any{argProject: args}})
		if err != nil || res.IsError || !strings.Contains(resultText(res), `"t1"`) {
			t.Fatalf("CallTool = %v %q", err, resultText(res))
		}
		if d := cmp.Diff([]string{want}, rec.paths); d != "" {
			t.Errorf("daemon requests (-want +got):\n%s", d)
		}
	}
}

func TestOA29DestructiveToolsAskForConfirmation(t *testing.T) {
	for _, tc := range []struct {
		tool, path string
	}{
		{ToolGo, "POST /api/v1/tasks/a1/go"},
		{ToolCancel, "POST /api/v1/tasks/a1/cancel"},
	} {
		t.Run(tc.tool+"/needs_confirm", func(t *testing.T) {
			rec := &recorder{body: `{"id":"cf-1","action":"go","task":"a1","expires_at":"2026-12-15T10:00:00Z"}`}
			url := rec.start(t)
			cs := connect(t, client.New(url, "tok", nil), url)
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool,
				Arguments: map[string]any{argTask: "a1"}})
			if err != nil || !res.IsError || !strings.Contains(resultText(res), "confirm=true") || len(rec.paths) != 0 {
				t.Errorf("%v %q sent %v; want a tool error asking for confirm=true and no call", err, resultText(res), rec.paths)
			}
			res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool,
				Arguments: map[string]any{argTask: "a1", argConfirm: true}})
			if err != nil || res.IsError || !strings.Contains(resultText(res), "waits for the owner's confirmation cf-1") ||
				!strings.Contains(resultText(res), "fanin confirm cf-1") || !slices.Equal(rec.paths, []string{tc.path}) {
				t.Errorf("%v %q sent %v; want the call %s", err, resultText(res), rec.paths, tc.path)
			}
		})
	}
}

func TestOA30CancelPassesTheReplacementAndReason(t *testing.T) {
	var got wire.CancelRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(wire.Confirmation{ID: "cf-1", Action: "cancel", Task: "a1"})
	}))
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolCancel, Arguments: map[string]any{
		argTask: "a1", "replacement": "a2", "reason": "obsolete", "cascade": true, argConfirm: true}})
	if err != nil || res.IsError || !strings.Contains(resultText(res), "cf-1") {
		t.Fatalf("CallTool = %v %q", err, resultText(res))
	}
	if got.Replacement != "a2" || got.Reason != "obsolete" || !got.Cascade {
		t.Errorf("body %+v; want replacement a2, reason obsolete and cascade (OA-22)", got)
	}
	t.Run("a_missing_task_calls_no_daemon", func(t *testing.T) {
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolCancel,
			Arguments: map[string]any{argTask: "", argConfirm: true}})
		if err != nil || !res.IsError || !strings.Contains(resultText(res), "needs a task") {
			t.Errorf("%v %q; want the missing-argument error", err, resultText(res))
		}
	})
}

func TestOA48SupersedePassesTheReplacementAndReason(t *testing.T) {
	var (
		got  wire.SupersedeRequest
		path string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(wire.Ack{Status: wire.StatusOK, Detail: "superseded"})
	}))
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolSupersede, Arguments: map[string]any{
		argTask: "a1", argBy: "a2", argReason: "redo"}})
	if err != nil || res.IsError || resultText(res) != "a1: superseded" {
		t.Fatalf("CallTool = %v %q", err, resultText(res))
	}
	if got.By != "a2" || got.Reason != "redo" || path != "POST /api/v1/tasks/a1/supersede" {
		t.Errorf("%s body %+v; want POST /api/v1/tasks/a1/supersede by a2 for redo", path, got)
	}
	t.Run("a_missing_task_or_replacement_calls_no_daemon", func(t *testing.T) {
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		for _, args := range []map[string]any{{argTask: "", argBy: "a2"}, {argTask: "a1", argBy: ""}} {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolSupersede, Arguments: args})
			if err != nil || !res.IsError || !strings.Contains(resultText(res), "needs task and by") {
				t.Errorf("%v: %v %q; want the missing-argument error", args, err, resultText(res))
			}
		}
	})
}

// TestST7WhyAnswersTheSentence: fanin_why reads GET /api/v1/tasks/{id}/why and answers its sentence (SCENARIOS ST-7).
func TestST7WhyAnswersTheSentence(t *testing.T) {
	t.Run("ST-7_why_tool_answers_the_sentence", func(t *testing.T) {
		rec := &recorder{body: `{"reason_code":"project_paused","sentence":"project alpha is paused, so task a1 does not start.","since":"2026-12-10T09:00:00Z"}`}
		url := rec.start(t)
		cs := connect(t, client.New(url, "tok", nil), url)
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolWhy,
			Arguments: map[string]any{argTask: "a1"}})
		if err != nil || res.IsError || !strings.Contains(resultText(res), "project alpha is paused") ||
			!strings.Contains(resultText(res), "project_paused") {
			t.Fatalf("CallTool = %v %q", err, resultText(res))
		}
		if d := cmp.Diff([]string{"GET /api/v1/tasks/a1/why"}, rec.paths); d != "" {
			t.Errorf("daemon requests (-want +got):\n%s", d)
		}
	})
	t.Run("ST-7_why_tool_needs_a_task", func(t *testing.T) {
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolWhy,
			Arguments: map[string]any{argTask: ""}})
		if err != nil || !res.IsError || !strings.Contains(resultText(res), "needs a task") {
			t.Errorf("%v %q; want the missing-argument error", err, resultText(res))
		}
	})
}

func TestOA60QueueBatchPassesTheOpsAndAnswersTheUndo(t *testing.T) {
	var (
		got  wire.QueueBatchRequest
		path string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(wire.QueueBatchResult{Status: wire.StatusOK, Revision: 7,
			Undo: wire.QueueBatchRequest{Revision: 7, Ops: []wire.QueueOp{{Task: "a2", Place: "top"}}}})
	}))
	t.Cleanup(srv.Close)
	cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolQueueBatch, Arguments: map[string]any{
		argProject: "alpha", "revision": 3, argOps: []map[string]any{{argTask: "a2", "place": "after", "ref": "a1"}, {argTask: "a2", argPriority: priorityHigh}}}})
	if err != nil || res.IsError {
		t.Fatalf("CallTool = %v %q", err, resultText(res))
	}
	want := wire.QueueBatchRequest{Revision: 3, Ops: []wire.QueueOp{{Task: "a2", Place: "after", Ref: "a1"}, {Task: "a2", Priority: priorityHigh}}}
	if d := cmp.Diff(want, got); path != "/api/v1/projects/alpha/queue/batch" || d != "" {
		t.Errorf("path %q, body (-want +got):\n%s", path, d)
	}
	if text := resultText(res); !strings.Contains(text, `"revision": 7`) || !strings.Contains(text, `"undo"`) {
		t.Errorf("text %q; want the revision and the undo batch", text)
	}
	t.Run("a_missing_argument_calls_no_daemon", func(t *testing.T) {
		cs := connect(t, client.New("http://127.0.0.1:1", "", nil), "http://127.0.0.1:1")
		for _, args := range []map[string]any{{argProject: "", argOps: []map[string]any{{argTask: "a1", "place": "top"}}}, {argProject: "alpha", argOps: []map[string]any{}}} {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolQueueBatch, Arguments: args})
			if err != nil || !res.IsError || !strings.Contains(resultText(res), "needs project and ops") {
				t.Errorf("%v: %v %q; want the missing-argument error", args, err, resultText(res))
			}
		}
	})
}
