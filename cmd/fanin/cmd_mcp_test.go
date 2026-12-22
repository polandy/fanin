package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/apimcp"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/ownermcp"
	"github.com/polandy/fanin/internal/queuemcp"
	"github.com/polandy/fanin/internal/store"
)

const (
	argTask   = "task"
	argExtra  = "extra"
	argAnswer = "answer"

	argConfirm = "confirm"
	argProject = "project"
	flagTier   = "--tier"
)

// mcpCall serves the owner server against url and calls one tool; it returns the text and the tool-error flag.
func mcpCall(t *testing.T, url, tool string, args map[string]any) (string, bool) {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := ownermcp.New(client.New(url, statusToken, nil), url, "test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", tool, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// queueAdd calls fanin_task_add of the queue tier against url.
func queueAdd(t *testing.T, url string, args map[string]any) (string, bool) {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := queuemcp.New(client.New(url, statusToken, nil), url, "test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: queuemcp.ToolTaskAdd, Arguments: args})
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

func TestQueueMCPTaskAddIN26(t *testing.T) {
	st, url := startIntakeDaemon(t)
	text, isErr := queueAdd(t, url, map[string]any{argProject: projAlpha, argTask: "fix it", "allowed_paths": []string{"a/"}})
	if !isErr || !strings.Contains(text, intake.WarnNoTests) || len(queued(t, st)) != 0 {
		t.Fatalf("IN-26 thin text: isError %v, text %q; want the refusal and nothing queued", isErr, text)
	}
	text, isErr = queueAdd(t, url, map[string]any{argProject: projAlpha, argTask: wholeTask, "allowed_paths": []string{"a/"}})
	ts := queued(t, st)
	if isErr || len(ts) != 1 || len(ts[0].AllowedPaths) != 1 || ts[0].AllowedPaths[0] != "a/" {
		t.Errorf("IN-26 complete task: isError %v, text %q, tasks %+v; want it queued with its scope", isErr, text, ts)
	}
}

// TestOwnerMCP runs the same cases through `fanin answer` and the MCP tool: one daemon route decides both.
func TestOwnerMCP(t *testing.T) {
	cases := []struct {
		name     string
		answer   string
		wantFail bool
		want     string
		sent     int
	}{
		{"OA-1_option_number_is_delivered", "2", false, "a1: option 2: no", 1},
		{"OA-1_invalid_option_is_refused_with_the_options", "go ahead", true, "1) yes, 2) no", 0},
		{"OA-1_option_out_of_range_is_refused_with_the_options", "7", true, "1) yes, 2) no", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/cli", func(t *testing.T) {
			_, del, url := startOwnerDaemon(t)
			code, out, errOut := ownerRun(t, url, "answer", "a1", tc.answer)
			text := out + errOut
			if (code != cli.ExitOK) != tc.wantFail || !strings.Contains(text, tc.want) || len(del.got) != tc.sent {
				t.Errorf("exit %d, output %q, sent %d; want fail=%v with %q, sent %d", code, text, len(del.got), tc.wantFail, tc.want, tc.sent)
			}
		})
		t.Run(tc.name+"/mcp", func(t *testing.T) {
			_, del, url := startOwnerDaemon(t)
			text, isErr := mcpCall(t, url, ownermcp.ToolAnswer, map[string]any{argTask: "a1", argAnswer: tc.answer})
			if isErr != tc.wantFail || !strings.Contains(text, tc.want) || len(del.got) != tc.sent {
				t.Errorf("isError %v, text %q, sent %d; want fail=%v with %q, sent %d", isErr, text, len(del.got), tc.wantFail, tc.want, tc.sent)
			}
		})
	}
	t.Run("OA-3_failed_delivery_is_a_tool_error", func(t *testing.T) {
		_, del, url := startOwnerDaemon(t)
		del.err = errPaneGone
		if text, isErr := mcpCall(t, url, ownermcp.ToolAnswer, map[string]any{argTask: "a1", argAnswer: "1"}); !isErr {
			t.Errorf("text %q, want a tool error", text)
		}
	})
	t.Run("questions_lists_the_open_question", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		text, isErr := mcpCall(t, url, ownermcp.ToolQuestions, map[string]any{})
		if isErr || !strings.Contains(text, "Proceed?") {
			t.Errorf("isError %v, text %q; want the open question", isErr, text)
		}
	})
	t.Run("status_filters_by_project", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		text, isErr := mcpCall(t, url, ownermcp.ToolStatus, map[string]any{argProject: projAlpha})
		if isErr || !strings.Contains(text, `"a1"`) {
			t.Errorf("isError %v, text %q; want task a1", isErr, text)
		}
		text, isErr = mcpCall(t, url, ownermcp.ToolStatus, map[string]any{argProject: "nope"})
		if !isErr || !strings.Contains(text, "known: "+projAlpha) {
			t.Errorf("isError %v, text %q; want an unknown-project error listing %s", isErr, text, projAlpha)
		}
	})
	t.Run("go_on_a_task_that_is_not_ready_is_a_tool_error", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if text, isErr := mcpCall(t, url, ownermcp.ToolGo, map[string]any{argTask: "a1", argConfirm: true}); !isErr ||
			strings.Contains(text, "confirm=true") {
			t.Errorf("text %q, want the daemon's refusal, not the confirmation prompt", text)
		}
	})
	t.Run("OA-29_go_and_cancel_are_refused_without_confirm_and_leave_the_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		for _, tool := range []string{ownermcp.ToolGo, ownermcp.ToolCancel} {
			if text, isErr := mcpCall(t, url, tool, map[string]any{argTask: "a1"}); !isErr || !strings.Contains(text, "confirm=true") {
				t.Errorf("%s: isError %v, text %q; want the confirmation prompt", tool, isErr, text)
			}
		}
		if ts := queued(t, st); len(ts) != 1 || ts[0].State != model.TaskNeedsOwner {
			t.Errorf("open tasks %+v; want a1 untouched in needs_owner", ts)
		}
	})
	t.Run("OA-78_go_through_the_cli_and_the_mcp_names_the_same_pending_confirmation", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, "answer", "a1", "1"); code != cli.ExitOK {
			t.Fatalf("answer: exit %d %s", code, errOut)
		}
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskGating, "")
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, "go", "a1")
		if code != cli.ExitOK {
			t.Fatalf("go: exit %d %s", code, errOut)
		}
		cliLine, _, _ := strings.Cut(out, ";")
		text, isErr := mcpCall(t, url, ownermcp.ToolGo, map[string]any{argTask: "a1", argConfirm: true})
		mcpLine, _, _ := strings.Cut(text, ";")
		if isErr || cliLine != mcpLine || !strings.HasPrefix(cliLine, "a1: go waits for the owner's confirmation cf-") {
			t.Errorf("cli %q, mcp %q (error %v); want the same pending confirmation", cliLine, mcpLine, isErr)
		}
		if !strings.Contains(text, "no MCP tool can approve") {
			t.Errorf("mcp %q; want it to say only the owner approves", text)
		}
		if task, err := st.Task(context.Background(), "a1"); err != nil || task.State != model.TaskGating {
			t.Errorf("a1 = %v %v, want gating until the owner approves", task.State, err)
		}
	})
	t.Run("OA-30_cancel_with_confirm_cancels_the_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		text, isErr := mcpCall(t, url, ownermcp.ToolCancel, map[string]any{argTask: "a1", argConfirm: true, "reason": "obsolete"})
		if isErr || !strings.HasPrefix(text, "a1: ") {
			t.Errorf("isError %v, text %q; want an ack for a1", isErr, text)
		}
		approveAll(t, url)
		if ts := queued(t, st); len(ts) != 0 {
			t.Errorf("open tasks %+v; want none after the cancel", ts)
		}
	})
	t.Run("OA-30_task_add_and_task_list_match_the_cli", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		text, isErr := mcpCall(t, url, ownermcp.ToolTaskAdd, map[string]any{argProject: projAlpha, argTask: "fix it"})
		if !isErr || !strings.Contains(text, intake.WarnNoTests) || len(queued(t, st)) != 0 {
			t.Fatalf("IN-26 task_add of a thin text: isError %v, text %q; want the refusal and nothing queued", isErr, text)
		}
		text, isErr = mcpCall(t, url, ownermcp.ToolTaskAdd, map[string]any{argProject: projAlpha, argTask: wholeTask,
			"allowed_paths": []string{"a/"}})
		if isErr || !strings.Contains(text, projAlpha) {
			t.Fatalf("task_add: isError %v, text %q; want the queued task", isErr, text)
		}
		if ts := queued(t, st); len(ts) != 1 || ts[0].Project != projAlpha {
			t.Fatalf("open tasks %+v; want one alpha task", ts)
		}
		list, isErr := mcpCall(t, url, ownermcp.ToolTaskList, map[string]any{argProject: projAlpha})
		if isErr || !strings.Contains(list, string(queued(t, st)[0].ID)) {
			t.Errorf("task_list: isError %v, text %q; want the queued task", isErr, list)
		}
		if code, out, errOut := taskRun(t, url, "task", "list", "--project", projAlpha); code != cli.ExitOK || !strings.Contains(out, string(queued(t, st)[0].ID)) {
			t.Errorf("fanin task list: exit %d, stdout %q, stderr %q; want the same task", code, out, errOut)
		}
		if text, isErr := mcpCall(t, url, ownermcp.ToolTaskAdd, map[string]any{argProject: projAlpha}); !isErr || !strings.Contains(text, "needs project and one of") {
			t.Errorf("task_add without text: isError %v, text %q; want a refusal", isErr, text)
		}
	})
}

func TestMCPCommandUsage(t *testing.T) {
	if code, _, _ := runArgs(t, defaultRegistry, nil, "mcp", "extra"); code != cli.ExitUsage {
		t.Errorf("extra argument: exit %d, want %d", code, cli.ExitUsage)
	}
	if code, _, _ := runArgs(t, defaultRegistry, nil, "mcp"); code != cli.ExitUsage {
		t.Errorf("no daemon URL: exit %d, want %d", code, cli.ExitUsage)
	}
}

// see SCENARIOS OA-84 and OA-88.
func TestOA84McpTierSelectsTheServer(t *testing.T) {
	const url = "http://127.0.0.1:1"
	toolNames := func(t *testing.T, srv *mcp.Server) []string {
		t.Helper()
		ctx := context.Background()
		st, ct := mcp.NewInMemoryTransports()
		ss, err := srv.Connect(ctx, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ss.Close() })
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		res, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range res.Tools {
			names = append(names, tool.Name)
		}
		return names
	}
	has := func(names []string, want string) bool {
		for _, n := range names {
			if n == want {
				return true
			}
		}
		return false
	}
	t.Run("default is the read-only server and needs no token", func(t *testing.T) {
		srv, err := newMCPServer(Globals{DaemonURL: url}, nil)
		if err != nil {
			t.Fatalf("newMCPServer: %v", err)
		}
		names := toolNames(t, srv)
		if !has(names, apimcp.ToolHosts) || has(names, ownermcp.ToolAnswer) || has(names, ownermcp.ToolGo) {
			t.Errorf("tools %v; want the read tools and no owner tool", names)
		}
	})
	t.Run("the read tier ignores an owner token", func(t *testing.T) {
		srv, err := newMCPServer(Globals{DaemonURL: url, Token: "secret"}, []string{flagTier, mcpTierRead})
		if err != nil || has(toolNames(t, srv), ownermcp.ToolAnswer) {
			t.Errorf("err %v; want the read-only server", err)
		}
	})
	t.Run("tier owner serves the owner tools and needs the token", func(t *testing.T) {
		srv, err := newMCPServer(Globals{DaemonURL: url, Token: "secret"}, []string{flagTier, "owner"})
		if err != nil {
			t.Fatalf("newMCPServer: %v", err)
		}
		names := toolNames(t, srv)
		if !has(names, ownermcp.ToolAnswer) || has(names, "fanin_confirm") || has(names, "fanin_approve") {
			t.Errorf("tools %v; want the owner tools and no approval tool", names)
		}
		if _, err := newMCPServer(Globals{DaemonURL: url}, []string{flagTier, "owner"}); !errors.Is(err, cli.ErrUsage) ||
			!strings.Contains(err.Error(), "FANIN_TOKEN") {
			t.Errorf("err %v; want a usage error naming FANIN_TOKEN", err)
		}
	})
	t.Run("a bad tier or argument is a usage error", func(t *testing.T) {
		for _, args := range [][]string{{flagTier, "root"}, {argExtra}} {
			if _, err := newMCPServer(Globals{DaemonURL: url, Token: "t"}, args); !errors.Is(err, cli.ErrUsage) {
				t.Errorf("args %v: err %v; want a usage error", args, err)
			}
		}
		if _, err := newMCPServer(Globals{}, nil); !errors.Is(err, cli.ErrUsage) {
			t.Errorf("no daemon URL: err %v; want a usage error", err)
		}
	})
	t.Run("OA-88_tier queue serves only task add and needs the queue token variable", func(t *testing.T) {
		srv, err := newMCPServer(Globals{DaemonURL: url, Getenv: func(k string) string {
			if k == envQueueToken {
				return "q"
			}
			return ""
		}}, []string{flagTier, "queue"})
		if err != nil {
			t.Fatalf("newMCPServer: %v", err)
		}
		if names := toolNames(t, srv); len(names) != 1 || names[0] != queuemcp.ToolTaskAdd {
			t.Errorf("tools %v; want only %s", names, queuemcp.ToolTaskAdd)
		}
		if _, err := newMCPServer(Globals{DaemonURL: url, Token: "owner", Getenv: func(string) string { return "" }}, []string{flagTier, "queue"}); !errors.Is(err, cli.ErrUsage) ||
			!strings.Contains(err.Error(), "FANIN_QUEUE_TOKEN") {
			t.Errorf("err %v; want a usage error naming FANIN_QUEUE_TOKEN, the owner token is no substitute", err)
		}
	})
}
