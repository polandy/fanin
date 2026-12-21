package faninmcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Argument names shared by the tests.
const (
	argText  = "text"
	argBogus = "bogus"
	argX     = "x"
)

// hints is the expected classification of a tool: read-only, destructive, idempotent.
type hints struct{ readOnly, destructive, idempotent bool }

func TestOA27WorkerToolsAreClassified(t *testing.T) {
	t.Run("OA-27_every_tool_is_classified", func(t *testing.T) {
		want := map[string]hints{
			ToolReport:   {false, false, true},
			ToolProgress: {false, false, true},
			ToolVerify:   {false, false, true},
			ToolAsk:      {false, false, false},
			ToolDecide:   {false, false, false},
			ToolReserve:  {false, false, false},
			ToolPRImages: {false, false, false},
			ToolPush:     {false, false, true},
		}
		cs := connect(t, newClient(t, "http://127.0.0.1:1"))
		res, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		if bad := Unclassified(res.Tools); len(bad) > 0 {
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

func TestOA27UnclassifiedFlagsABareTool(t *testing.T) {
	t.Run("OA-27_a_bare_tool_is_flagged", func(t *testing.T) {
		tools := []*mcp.Tool{
			ReadOnlyTool(&mcp.Tool{Name: "ok_read"}, "Read"),
			WriteTool(&mcp.Tool{Name: "ok_write"}, "Write", true, false),
			{Name: "bare"},
			{Name: "titled_only", Title: "Titled"},
			{Name: "untitled", Annotations: &mcp.ToolAnnotations{}},
		}
		want := []string{"bare", "titled_only", "untitled"}
		if d := cmp.Diff(want, Unclassified(tools)); d != "" {
			t.Errorf("Unclassified (-want +got):\n%s", d)
		}
	})
}

func TestOA28UnknownArgumentIsInvalidParams(t *testing.T) {
	t.Run("OA-28_unknown_argument_is_invalid_params", func(t *testing.T) {
		var hit int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hit++
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)
		cs := connect(t, newClient(t, srv.URL))
		for tool, args := range map[string]map[string]any{
			ToolProgress: {argText: argX, argBogus: 1},
			ToolVerify:   {argBogus: true},
			ToolPush:     {argBranchIn: "b", argBogus: 1},
			ToolReport:   {"kind": "nothing", argText: "t", argBogus: argX},
		} {
			t.Run(tool, func(t *testing.T) {
				_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
				var rpcErr *jsonrpc.Error
				if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams || !strings.Contains(rpcErr.Message, `"`+argBogus+`"`) {
					t.Fatalf("err = %v; want -32602 naming bogus", err)
				}
			})
		}
		if hit != 0 {
			t.Errorf("daemon got %d requests; an unknown argument must have no side effect", hit)
		}
		t.Run("a_known_argument_still_works", func(t *testing.T) {
			if text, isErr := call(t, cs, ToolProgress, map[string]any{argText: argX}); isErr {
				t.Errorf("text %q, want success", text)
			}
			if hit != 1 {
				t.Errorf("daemon got %d requests, want 1", hit)
			}
		})
	})
}
