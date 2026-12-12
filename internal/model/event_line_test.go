package model_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const (
	lineGate  = "github"
	lineReady = "ready #7: ok"
	lineFrom  = "working"
	lineRepo  = "o/r"
)

const lineHead = "0123456789abcdef0123456789abcdef01234567"

func verdictEvent(t *testing.T, v model.GateVerdict) model.Event {
	t.Helper()
	detail, attrs, err := v.Record()
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	return model.Event{Type: model.EventGateVerdict, Detail: detail, Attrs: attrs, At: v.At}
}

// TestGateVerdictAttrs: a gate_verdict keeps its fields in attrs and only the summary in detail (SCENARIOS EA-15).
func TestGateVerdictAttrs(t *testing.T) {
	t.Run("EA-15_a_new_verdict_round_trips_through_attrs_with_the_summary_as_detail", func(t *testing.T) {
		v := model.GateVerdict{Gate: lineGate, State: model.VerdictRed, PR: 42, Repo: lineRepo, Head: lineHead,
			Red: []string{"build", "lint"}, Cause: "build:step", Reason: model.ReasonCIRed, Repeat: true,
			Summary: "CI red: build, lint", Reviewer: "fanin/review", At: verdictAt}
		ev := verdictEvent(t, v)
		if ev.Detail != v.Summary {
			t.Errorf("detail = %q, want the summary %q", ev.Detail, v.Summary)
		}
		if err := ev.Attrs.Validate(model.EventGateVerdict); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		got, err := model.GateVerdictOf(ev)
		if err != nil {
			t.Fatalf("GateVerdictOf: %v", err)
		}
		if got.Line() != v.Line() || got.Head != v.Head || got.Cause != v.Cause || !got.Repeat ||
			strings.Join(got.Red, ",") != "build,lint" || got.Repo != lineRepo || got.Reviewer != v.Reviewer ||
			got.Reason != v.Reason || got.Gate != lineGate || !got.At.Equal(v.At) {
			t.Errorf("GateVerdictOf = %+v, want %+v", got, v)
		}
		if line := model.EventLine(ev); line != "red #42: CI red: build, lint" {
			t.Errorf("EventLine = %q, want the verdict line", line)
		}
	})

	t.Run("EA-15_a_pending_verdict_without_a_gate_keeps_its_state", func(t *testing.T) {
		v := model.GateVerdict{State: model.VerdictPending, PR: 3, Summary: model.GateUnreadNote, At: verdictAt}
		got, err := model.GateVerdictOf(verdictEvent(t, v))
		if err != nil || got.State != model.VerdictPending || got.PR != 3 {
			t.Errorf("GateVerdictOf = %+v, %v; want pending PR 3", got, err)
		}
	})

	t.Run("EA-15_an_old_verdict_row_still_renders", func(t *testing.T) {
		v := model.GateVerdict{Gate: lineGate, State: model.VerdictGreen, Ready: true, PR: 7, Summary: "ok", At: verdictAt}
		record, err := v.Detail()
		if err != nil {
			t.Fatal(err)
		}
		for name, ev := range map[string]model.Event{
			"record": {Type: model.EventGateVerdict, Detail: record,
				Attrs: model.Attrs{model.AttrVerdict: "green", model.AttrReady: model.AttrTrue, model.AttrPR: "7",
					model.AttrSummary: "ok"}, At: verdictAt},
			"line": {Type: model.EventGateVerdict, Detail: lineReady, At: verdictAt},
		} {
			got, err := model.GateVerdictOf(ev)
			if err != nil || got.Line() != lineReady {
				t.Errorf("%s: GateVerdictOf = %q, %v; want %q", name, got.Line(), err, lineReady)
			}
			if line := model.EventLine(ev); line != lineReady {
				t.Errorf("%s: EventLine = %q", name, line)
			}
		}
	})

	t.Run("EA-15_a_malformed_attr_is_invalid_attrs", func(t *testing.T) {
		for name, attrs := range map[string]model.Attrs{
			"pr_not_a_number": {model.AttrGate: lineGate, model.AttrPR: "seven"},
			"red_not_json":    {model.AttrGate: lineGate, model.AttrPR: "7", model.AttrRed: "build"},
			"unknown_key":     {model.AttrGate: lineGate, model.AttrPR: "7", "bogus": "x"},
		} {
			if _, err := model.GateVerdictOf(model.Event{Type: model.EventGateVerdict, Detail: "s", Attrs: attrs}); !errors.Is(err, model.ErrInvalidAttrs) {
				t.Errorf("%s: err = %v; want ErrInvalidAttrs", name, err)
			}
		}
	})
}

// TestEventLines: review_result and run_state render their old line from attrs plus a short detail (SCENARIOS EA-15).
func TestEventLines(t *testing.T) {
	t.Run("EA-15_a_review_result_renders_the_pr_head_and_error", func(t *testing.T) {
		attrs := model.Attrs{model.AttrVerdict: "failed", model.AttrRound: "1", model.AttrHead: lineHead}
		for name, tc := range map[string]struct{ detail, want string }{
			"new":       {"#42", "#42 head " + lineHead},
			"new_error": {"#42: boom", "#42 head " + lineHead + ": boom"},
			"old":       {"#42 head " + lineHead, "#42 head " + lineHead},
			"old_error": {"#42 head " + lineHead + ": boom", "#42 head " + lineHead + ": boom"},
			"no_head":   {"not ready", "not ready"},
		} {
			a := attrs
			if name == "no_head" {
				a = model.Attrs{model.AttrVerdict: "failed", model.AttrRound: "1"}
			}
			ev := model.Event{Type: model.EventReviewResult, Detail: tc.detail, Attrs: a}
			if got := model.EventLine(ev); got != tc.want {
				t.Errorf("%s: EventLine = %q, want %q", name, got, tc.want)
			}
		}
	})

	t.Run("EA-15_a_run_state_renders_its_transition_from_attrs", func(t *testing.T) {
		for name, tc := range map[string]struct {
			ev   model.Event
			want string
		}{
			"new": {model.Event{Type: model.EventRunState,
				Attrs: model.Attrs{model.AttrRunState: "reported", model.AttrRunFrom: lineFrom}}, lineFrom + " -> reported"},
			"old": {model.Event{Type: model.EventRunState, Detail: lineFrom + " -> reported",
				Attrs: model.Attrs{model.AttrRunState: "reported"}}, lineFrom + " -> reported"},
			"text": {model.Event{Type: model.EventRunState, Detail: "pane quiet",
				Attrs: model.Attrs{model.AttrRunState: "stalled", model.AttrRunFrom: lineFrom}}, "pane quiet"},
		} {
			if got := model.EventLine(tc.ev); got != tc.want {
				t.Errorf("%s: EventLine = %q, want %q", name, got, tc.want)
			}
		}
	})

	t.Run("EA-15_other_types_render_their_detail", func(t *testing.T) {
		if got := model.EventLine(model.Event{Type: model.EventMerged, Detail: "merged #4"}); got != "merged #4" {
			t.Errorf("EventLine = %q", got)
		}
	})
}
