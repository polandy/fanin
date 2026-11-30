package faninmcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestVerifyTool covers SCENARIOS AW-17: fanin_verify posts to the run's verify route and shows the compact result.
func TestVerifyTool(t *testing.T) {
	fake := &fakeDaemon{status: http.StatusOK,
		body: `{"outcome":"fail","passed":["lint"],"step":"test","detail":"exit 2","log":"FAIL TestY"}`}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolVerify, map[string]any{})
	if want := "verify fail at step test (exit 2); passed before: lint\nFAIL TestY"; isErr || text != want {
		t.Errorf("%s = %q (error %v), want %q", ToolVerify, text, isErr, want)
	}
	want := []request{{Path: "/api/v1/runs/r2/verify", Auth: "Bearer " + testToken, Body: `{}`}}
	if diff := cmp.Diff(want, fake.got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
	t.Run("AW-20_refusal_is_a_tool_error", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusConflict,
			body: `{"error":{"code":"conflict","message":"project alpha has no verify steps"}}`}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolVerify, map[string]any{})
		if !isErr || !strings.Contains(text, "no verify steps") {
			t.Errorf("text = %q (error %v), want the refusal", text, isErr)
		}
	})
	t.Run("AW-17_unreadable_answer_is_a_tool_error", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusOK, body: `{"status":"ok"}`})
		t.Cleanup(srv.Close)
		if text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolVerify, map[string]any{}); !isErr {
			t.Errorf("text = %q, want a tool error for an answer without outcome", text)
		}
	})
}

func TestVerifyResultText(t *testing.T) {
	cases := []struct {
		name string
		in   VerifyResult
		want string
	}{
		{"pass", VerifyResult{Outcome: OutcomePass, Passed: []string{"lint", "test"}}, "verify pass: lint, test"},
		{"busy_first_step", VerifyResult{Outcome: OutcomeBusy, Step: "test", Detail: "lease held"},
			"verify busy at step test (lease held)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.Text(); got != tc.want {
				t.Errorf("Text = %q, want %q", got, tc.want)
			}
		})
	}
}
