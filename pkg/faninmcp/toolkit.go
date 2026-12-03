package faninmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// methodCallTool and methodListTools are the MCP methods the argument check hooks into.
const (
	methodCallTool  = "tools/call"
	methodListTools = "tools/list"
)

// ReadOnlyTool classifies t as a tool that changes nothing and touches no open world, with the human title.
func ReadOnlyTool(t *mcp.Tool, title string) *mcp.Tool {
	return classify(t, title, true, false, true)
}

// WriteTool classifies t as a tool that changes state in the closed fanin world. destructive marks one that
// cannot be undone or discards work; idempotent marks one a repeat of which has no further effect.
func WriteTool(t *mcp.Tool, title string, destructive, idempotent bool) *mcp.Tool {
	return classify(t, title, false, destructive, idempotent)
}

func classify(t *mcp.Tool, title string, readOnly, destructive, idempotent bool) *mcp.Tool {
	closedWorld := false
	t.Title = title
	t.Annotations = &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    readOnly,
		DestructiveHint: &destructive,
		IdempotentHint:  idempotent,
		OpenWorldHint:   &closedWorld,
	}
	return t
}

// Unclassified names the tools that lack a title or one of the four hints, so a new tool cannot ship without
// them.
func Unclassified(tools []*mcp.Tool) []string {
	var out []string
	for _, t := range tools {
		a := t.Annotations
		if t.Title == "" || a == nil || a.Title == "" || a.DestructiveHint == nil || a.OpenWorldHint == nil {
			out = append(out, t.Name)
		}
	}
	return out
}

// RejectUnknownArguments makes srv answer a tool call that names an argument the tool's input schema lacks
// with a -32602 error naming the key; the handler never runs.
func RejectUnknownArguments(srv *mcp.Server) {
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != methodCallTool {
				return next(ctx, method, req)
			}
			cr, ok := req.(*mcp.CallToolRequest)
			if !ok || cr.Params == nil || len(cr.Params.Arguments) == 0 {
				return next(ctx, method, req)
			}
			var args map[string]json.RawMessage
			if err := json.Unmarshal(cr.Params.Arguments, &args); err != nil {
				return next(ctx, method, req) // not an object: the SDK's own validation names it
			}
			if err := checkArguments(ctx, next, cr, args); err != nil {
				return nil, err
			}
			return next(ctx, method, req)
		}
	})
}

func checkArguments(ctx context.Context, next mcp.MethodHandler, cr *mcp.CallToolRequest, args map[string]json.RawMessage) error {
	known, found, err := toolProperties(ctx, next, cr, cr.Params.Name)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	var unknown []string
	for k := range args {
		if !slices.Contains(known, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	slices.Sort(known)
	for i, k := range unknown {
		unknown[i] = strconv.Quote(k)
	}
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams,
		Message: fmt.Sprintf("%s: unknown argument %s; known arguments: %s; nothing was done",
			cr.Params.Name, strings.Join(unknown, ", "), strings.Join(known, ", "))}
}

// toolProperties lists the argument names of tool from the server's own tool list, so it holds for inferred and
// hand-written schemas alike.
func toolProperties(ctx context.Context, next mcp.MethodHandler, cr *mcp.CallToolRequest, tool string) ([]string, bool, error) {
	res, err := next(ctx, methodListTools, &mcp.ServerRequest[*mcp.ListToolsParams]{Session: cr.Session,
		Params: &mcp.ListToolsParams{}})
	if err != nil {
		return nil, false, fmt.Errorf("faninmcp: list tools to check the arguments of %s: %w", tool, err)
	}
	lr, ok := res.(*mcp.ListToolsResult)
	if !ok {
		return nil, false, fmt.Errorf("faninmcp: tools/list answered %T, want *mcp.ListToolsResult", res)
	}
	for _, t := range lr.Tools {
		if t.Name != tool {
			continue
		}
		b, err := json.Marshal(t.InputSchema)
		if err != nil {
			return nil, false, fmt.Errorf("faninmcp: encode the schema of %s: %w", tool, err)
		}
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, false, fmt.Errorf("faninmcp: decode the schema of %s: %w", tool, err)
		}
		names := make([]string, 0, len(s.Properties))
		for k := range s.Properties {
			names = append(names, k)
		}
		return names, true, nil
	}
	return nil, false, nil
}
