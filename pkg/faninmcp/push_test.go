package faninmcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	pushBranch  = "feat/875-push"
	pushAnswer  = `{"pushed":"c0ffee","pr":12,"url":"https://github.com/acme/widget/pull/12","opened":true}`
	argBranchIn = "branch"
)

// TestRH37PushTool covers SCENARIOS RH-37 on the worker side: fanin_push posts the branch and optional PR text to
// the run's push route and shows the PR; a refusal or a delivery error is a tool error, never a success.
func TestRH37PushTool(t *testing.T) {
	t.Run("RH-37_posts_the_branch_and_answers_the_pr", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusOK, body: pushAnswer}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolPush,
			map[string]any{argBranchIn: pushBranch, "title": "feat: x", "body": "why"})
		if isErr || !strings.Contains(text, "https://github.com/acme/widget/pull/12") || !strings.Contains(text, "opened") {
			t.Errorf("%s = %q (error %v), want the opened PR URL", ToolPush, text, isErr)
		}
		want := []request{{Path: "/api/v1/runs/r2/push", Auth: "Bearer " + testToken,
			Body: `{"branch":"feat/875-push","title":"feat: x","body":"why"}`}}
		if diff := cmp.Diff(want, fake.got); diff != "" {
			t.Errorf("requests (-want +got):\n%s", diff)
		}
	})
	t.Run("RH-37_title_and_body_are_optional", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusOK, body: `{"pushed":"c0ffee","pr":12,"url":"u","opened":false}`}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolPush, map[string]any{argBranchIn: pushBranch})
		if isErr || !strings.Contains(text, "reused") {
			t.Errorf("%s = %q (error %v), want the reused PR", ToolPush, text, isErr)
		}
		if len(fake.got) != 1 || fake.got[0].Body != `{"branch":"feat/875-push"}` {
			t.Errorf("requests = %+v, want one with only the branch", fake.got)
		}
	})
	t.Run("RH-43_an_updated_pr_text_is_told", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusOK,
			body: `{"pushed":"c0ffee","pr":12,"url":"u","opened":false,"updated":true}`})
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolPush,
			map[string]any{argBranchIn: pushBranch, "body": "new"})
		if isErr || !strings.Contains(text, "set the text of the open PR #12") {
			t.Errorf("%s = %q (error %v), want the updated PR text named", ToolPush, text, isErr)
		}
	})
	t.Run("RH-37_delivery_error_is_a_tool_error", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusBadGateway,
			body: `{"error":{"code":"delivery_failed","message":"sched: push failed: push of feat/875-push refused"}}`})
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolPush, map[string]any{argBranchIn: pushBranch})
		if !isErr || !strings.Contains(text, "refused") {
			t.Errorf("text = %q (error %v), want the delivery error", text, isErr)
		}
	})
	t.Run("RH-37_answer_without_a_pr_is_an_error", func(t *testing.T) {
		for _, body := range []string{okBody, `{"pushed":"c0ffee","pr":0,"url":"u"}`, `{"pushed":"c0ffee","pr":3}`} {
			srv := httptest.NewServer(&fakeDaemon{status: http.StatusOK, body: body})
			t.Cleanup(srv.Close)
			_, err := newClient(t, srv.URL).Push(t.Context(), Push{Branch: pushBranch})
			if !errors.Is(err, ErrAnswer) {
				t.Errorf("Push with answer %s = %v, want ErrAnswer", body, err)
			}
		}
	})
	t.Run("RH-36_force_is_no_argument", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusOK, body: pushAnswer}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		_, err := connect(t, newClient(t, srv.URL)).CallTool(t.Context(), &mcp.CallToolParams{Name: ToolPush,
			Arguments: map[string]any{argBranchIn: pushBranch, "force": true}})
		var rpcErr *jsonrpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams || !strings.Contains(rpcErr.Message, "force") {
			t.Errorf("err = %v; want -32602 naming force", err)
		}
		if len(fake.got) != 0 {
			t.Errorf("requests = %v, want none", fake.got)
		}
	})
	t.Run("RH-37_empty_branch_sends_nothing", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusOK, body: pushAnswer}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolPush, map[string]any{argBranchIn: " "})
		if !isErr || !strings.Contains(text, "branch") || strings.Contains(text, "cannot reach") {
			t.Errorf("text = %q (error %v), want a refusal naming the branch", text, isErr)
		}
		if len(fake.got) != 0 {
			t.Errorf("requests = %v, want none", fake.got)
		}
	})
}

// TestRH37PushToolSchema covers SCENARIOS RH-37: the branch is required, title and body optional, nothing else,
// so a force flag is no argument at all.
func TestRH37PushToolSchema(t *testing.T) {
	res, err := connect(t, newClient(t, "http://127.0.0.1:1")).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	i := slices.IndexFunc(res.Tools, func(tl *mcp.Tool) bool { return tl.Name == ToolPush })
	if i < 0 {
		t.Fatalf("tools have no %s", ToolPush)
	}
	schema, ok := res.Tools[i].InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("input schema is %T, want an object", res.Tools[i].InputSchema)
	}
	props, _ := schema["properties"].(map[string]any)
	var names []string
	for k := range props {
		names = append(names, k)
	}
	slices.Sort(names)
	if d := cmp.Diff([]string{"body", argBranchIn, "title"}, names); d != "" {
		t.Errorf("properties (-want +got):\n%s", d)
	}
	if d := cmp.Diff([]any{argBranchIn}, schema["required"]); d != "" {
		t.Errorf("required (-want +got):\n%s", d)
	}
	for _, want := range []string{"correct the PR text", "no new commit", "whole new body"} { // see SCENARIOS RH-46
		if !strings.Contains(res.Tools[i].Description, want) {
			t.Errorf("RH-46: description %q lacks %q", res.Tools[i].Description, want)
		}
	}
	if !strings.Contains(res.Tools[i].Description, "never forced") {
		t.Errorf("description %q does not say the push is never forced", res.Tools[i].Description)
	}
}

// TestAW73PushAnswerText covers SCENARIOS AW-73: the answer text names the missing decisions after the note.
func TestAW73PushAnswerText(t *testing.T) {
	base := PushAnswer{Pushed: "c0ffee", PR: 12, URL: "https://example.test/pull/12", Note: "a note"}
	if got := base.Text(); strings.Contains(got, "misses decisions") {
		t.Errorf("AW-73: text = %q, want no decisions named", got)
	}
	base.Missing = MissingDecisionsText([]string{"Two policies or one?"})
	got := base.Text()
	for _, want := range []string{"a note\nthe PR description misses decisions: name each under ## Decisions (self)",
		"- Two policies or one?", "call " + ToolPush + " with your branch and the whole new body"} {
		if !strings.Contains(got, want) {
			t.Errorf("AW-73: text = %q, want %q", got, want)
		}
	}
}
