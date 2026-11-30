package ownermcp

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
)

const (
	argTask   = "task"
	argAnswer = "answer"

	argPriority  = "priority"
	priorityHigh = "high"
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
		ToolGo:        {argTask: "a1"},
		ToolStatus:    {},
		ToolResume:    {argTask: "a1"},
		ToolRelease:   {argTask: "a2"},
		ToolPriority:  {argTask: "a2", argPriority: priorityHigh},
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
