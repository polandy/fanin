package faninmcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestAskTool covers SCENARIOS AW-21: fanin_ask posts the question to the run's ask route and shows the answer.
func TestAskTool(t *testing.T) {
	args := map[string]any{"question": "ship?", "recommended": 1, "options": []any{
		map[string]any{"label": "yes", "description": "merge today"}, map[string]any{"label": "no"}}}
	fake := &fakeDaemon{status: http.StatusOK, body: `{"question_id":"q1","answer":"no","option":2,"owner":true}`}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolAsk, args)
	if want := "the owner picked option 2: no"; isErr || text != want {
		t.Errorf("%s = %q (error %v), want %q", ToolAsk, text, isErr, want)
	}
	want := []request{{Path: "/api/v1/runs/r2/ask", Auth: "Bearer " + testToken,
		Body: `{"question":"ship?","options":[{"label":"yes","description":"merge today"},{"label":"no"}],"recommended":1}`}}
	if diff := cmp.Diff(want, fake.got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
	t.Run("AW-25_refusal_is_a_tool_error", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusBadRequest,
			body: `{"error":{"code":"bad_request","message":"model: invalid owner question: 1 options; give 2 to 4"}}`}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolAsk, args)
		if !isErr || !strings.Contains(text, "give 2 to 4") {
			t.Errorf("text = %q (error %v), want the refusal", text, isErr)
		}
	})
	t.Run("AW-21_unreadable_answer_is_a_tool_error", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusOK, body: `{"question_id":"q1"}`})
		t.Cleanup(srv.Close)
		if text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolAsk, args); !isErr {
			t.Errorf("text = %q, want a tool error for an answer without text", text)
		}
	})
}

func TestAskAnswerText(t *testing.T) {
	cases := []struct {
		name string
		in   AskAnswer
		want string
	}{
		{"AW-21_option", AskAnswer{Answer: "ship", Option: 1, Owner: true}, "the owner picked option 1: ship"},
		{"AW-22_free_text", AskAnswer{Answer: "use redis", Owner: true}, "the owner answered: use redis"},
		{"AW-23_closed_by_fanin", AskAnswer{Answer: "answered in the pane"},
			"fanin closed the question without an owner answer: answered in the pane; " + askClosedHint},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.Text(); got != tc.want {
				t.Errorf("Text = %q, want %q", got, tc.want)
			}
		})
	}
}
