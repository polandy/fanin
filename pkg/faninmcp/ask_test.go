package faninmcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// optLabel is the key of an option's label in the tool arguments.
const optLabel = "label"

// TestAskTool covers SCENARIOS AW-24: fanin_ask posts the question to the run's ask route and shows the answer.
func TestAskTool(t *testing.T) {
	args := map[string]any{"question": "ship?", "recommended": 1, "class": ClassRelease, "options": []any{
		map[string]any{optLabel: "yes", "description": "merge today"}, map[string]any{optLabel: "no"}}}
	fake := &fakeDaemon{status: http.StatusOK, body: `{"question_id":"q1","answer":"no","option":2,"owner":true}`}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolAsk, args)
	if want := "the owner picked option 2: no; " + SpecHint; isErr || text != want {
		t.Errorf("%s = %q (error %v), want %q", ToolAsk, text, isErr, want)
	}
	want := []request{{Path: "/api/v1/runs/r2/ask", Auth: "Bearer " + testToken,
		Body: `{"question":"ship?","options":[{"label":"yes","description":"merge today"},{"label":"no"}],"recommended":1,"class":"release"}`}}
	if diff := cmp.Diff(want, fake.got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
	t.Run("AW-28_refusal_is_a_tool_error", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusBadRequest,
			body: `{"error":{"code":"bad_request","message":"model: invalid owner question: 1 options; give 2 to 4"}}`}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolAsk, args)
		if !isErr || !strings.Contains(text, "give 2 to 4") {
			t.Errorf("text = %q (error %v), want the refusal", text, isErr)
		}
	})
	t.Run("AW-24_unreadable_answer_is_a_tool_error", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusOK, body: `{"question_id":"q1"}`})
		t.Cleanup(srv.Close)
		if text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolAsk, args); !isErr {
			t.Errorf("text = %q, want a tool error for an answer without text", text)
		}
	})
}

// TestAskAnswerText covers the tool result per answer kind; an owner answer ends with the spec hint, see SCENARIOS OA-66.
func TestAskAnswerText(t *testing.T) {
	cases := []struct {
		name string
		in   AskAnswer
		want string
	}{
		{"AW-24 OA-66_option", AskAnswer{Answer: "ship", Option: 1, Owner: true}, "the owner picked option 1: ship; " + SpecHint},
		{"AW-25 OA-66_free_text", AskAnswer{Answer: "use redis", Owner: true}, "the owner answered: use redis; " + SpecHint},
		{"AW-26_closed_by_fanin", AskAnswer{Answer: "answered in the pane"},
			"fanin closed the question without an owner answer: answered in the pane; " + askClosedHint},
		{"SC-56_picked_by_fanind", AskAnswer{Answer: "Widen allowed_paths", Option: 1, PickedByFanind: true,
			Widened: []string{"a/b.go", "docs/c.md"}},
			"fanind picked option 1: Widen allowed_paths; allowed_paths now covers: a/b.go, docs/c.md"},
		{"SC-56_picked_by_fanind_without_paths", AskAnswer{Answer: "ship", Option: 2, PickedByFanind: true},
			"fanind picked option 2: ship"},
		{"SC-56_older_daemon_without_the_flag", AskAnswer{Answer: "Widen allowed_paths"},
			"fanin closed the question without an owner answer: Widen allowed_paths; " + askClosedHint},
		{"OA-45_routine_refusal", AskAnswer{Routine: true, Answer: AskRoutineAnswer}, AskRoutineAnswer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.Text(); got != tc.want {
				t.Errorf("Text = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDecideTool covers SCENARIOS OA-40, OA-41: fanin_decide posts to the decide route and a refusal is a tool error.
func TestDecideTool(t *testing.T) {
	args := map[string]any{"question": "name the helper?", "chosen": 1, "why": "matches the package", "routine": true,
		"options": []any{map[string]any{optLabel: "parse"}, map[string]any{optLabel: "read"}}}
	t.Run("OA-40 OA-64_records_names_the_spec_rule_and_goes_on", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusOK, body: `{"decision_id":"d1"}`}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolDecide, args)
		if isErr || !strings.Contains(text, "decision d1 recorded") || !strings.Contains(text, DecisionSpecRule) {
			t.Errorf("%s = %q (error %v), want the recorded note", ToolDecide, text, isErr)
		}
		want := []request{{Path: "/api/v1/runs/r2/decide", Auth: "Bearer " + testToken,
			Body: `{"question":"name the helper?","options":[{"label":"parse"},{"label":"read"}],"chosen":1,"why":"matches the package","routine":true}`}}
		if diff := cmp.Diff(want, fake.got); diff != "" {
			t.Errorf("requests (-want +got):\n%s", diff)
		}
	})
	t.Run("OA-46_important_travels_to_the_daemon", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusOK, body: `{"decision_id":"d1"}`}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		imp := map[string]any{"important": true}
		for k, v := range args {
			imp[k] = v
		}
		if text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolDecide, imp); isErr {
			t.Fatalf("%s = %q, want the recorded note", ToolDecide, text)
		}
		if len(fake.got) != 1 || !strings.Contains(fake.got[0].Body, `"important":true`) {
			t.Errorf("requests = %+v, want important:true in the body", fake.got)
		}
	})
	t.Run("OA-41_refusal_is_a_tool_error", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusConflict,
			body: `{"error":{"code":"conflict","message":"task has a high-impact label; ask the owner with fanin_ask instead"}}`})
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolDecide, args)
		if !isErr || !strings.Contains(text, "fanin_ask") {
			t.Errorf("text = %q (error %v), want the refusal", text, isErr)
		}
	})
	t.Run("OA-40_answer_without_id_is_a_tool_error", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusOK, body: `{}`})
		t.Cleanup(srv.Close)
		if text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolDecide, args); !isErr {
			t.Errorf("text = %q, want a tool error for an answer without an ID", text)
		}
	})
}

// TestNonRoutineClasses covers SCENARIOS OA-45: five owner-only classes, each with a key and a text.
func TestNonRoutineClasses(t *testing.T) {
	want := []string{ClassSecret, ClassDelete, ClassRelease, ClassDeploy, ClassIrreversible}
	var got []string
	for _, c := range NonRoutineClasses {
		got = append(got, c.Key)
		if c.Text == "" || !strings.Contains(NonRoutineText(), c.Text) {
			t.Errorf("class %q: text %q missing from NonRoutineText", c.Key, c.Text)
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("class keys (-want +got):\n%s", diff)
	}
}
