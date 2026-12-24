package model

import (
	"errors"
	"testing"
)

// TestEventAttrs: see SCENARIOS SF-9. Attrs carry only the keys and values their event type allows (SCENARIOS EA-1, EA-2).
func TestEventAttrs(t *testing.T) {
	ok := []struct {
		name  string
		typ   EventType
		attrs Attrs
		want  string
	}{
		{"EA-1_red_gate_verdict", EventGateVerdict,
			Attrs{AttrVerdict: string(VerdictRed), AttrReason: string(ReasonCIRed)},
			`{"reason":"ci_red","verdict":"red"}`},
		{"EA-1_review_result", EventReviewResult,
			Attrs{AttrVerdict: string(ReviewFailed), AttrRound: "2", AttrHead: "abc123"},
			`{"head":"abc123","round":"2","verdict":"failed"}`},
		{"EA-1_nudge", EventWorkerNudged, Attrs{AttrKind: string(NudgeKindFix)}, `{"kind":"fix"}`},
		{"EA-1_stall", EventRunState, Attrs{AttrReason: string(StallQuiet)}, `{"reason":"quiet"}`},
		{"EA-1_rollover", EventRunState, Attrs{AttrReason: string(RolloverFixBudget)}, `{"reason":"fix_budget"}`},
		{"EA-1_question", EventQuestionAsked, Attrs{AttrKind: string(QuestionArtefact)}, `{"kind":"artefact"}`},
		{"EA-1_answer", EventQuestionAnswered,
			Attrs{AttrKind: string(QuestionReal), AttrAnsweredBy: string(AnswererOrchestrator)},
			`{"answered_by":"orchestrator","kind":"real"}`},
		{"SC-53_report", EventResultReported, Attrs{AttrPR: "42", AttrBranch: "feat/b"}, `{"branch":"feat/b","pr":"42"}`},
		{"SC-46_refused_scope_question", EventAutoRefused, Attrs{AttrRule: "a rule", AttrQuestion: "q1"},
			`{"question":"q1","rule":"a rule"}`},
		{"SC-46_its_answer", EventQuestionAnswered, Attrs{AttrRule: "a rule"}, `{"rule":"a rule"}`},
		{"EA-1_none", EventMerged, nil, ""},
		{"SF-9_capacity_changed", EventCapacityChanged,
			Attrs{AttrHost: "h1", AttrSlots: "0", AttrReachable: "false"},
			`{"host":"h1","reachable":"false","slots":"0"}`},
	}
	for _, tc := range ok {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.attrs.Encode(tc.typ)
			if err != nil || got != tc.want {
				t.Fatalf("Encode(%s) = %q, %v; want %q", tc.typ, got, err, tc.want)
			}
			back, err := ParseAttrs(tc.typ, got)
			if err != nil || len(back) != len(tc.attrs) {
				t.Fatalf("ParseAttrs(%q) = %v, %v; want %v", got, back, err, tc.attrs)
			}
			for k, v := range tc.attrs {
				if back[k] != v {
					t.Errorf("round trip %s = %q, want %q", k, back[k], v)
				}
			}
		})
	}
	bad := []struct {
		name  string
		typ   EventType
		attrs Attrs
	}{
		{"EA-2_unknown_key", EventGateVerdict, Attrs{"colour": "red"}},
		{"EA-2_key_of_another_type", EventWorkerNudged, Attrs{AttrReason: string(ReasonCIRed)}},
		{"EA-2_unknown_value", EventGateVerdict, Attrs{AttrVerdict: "orange"}},
		{"EA-2_value_of_another_key", EventWorkerNudged, Attrs{AttrKind: string(QuestionReal)}},
		{"EA-2_round_not_a_number", EventReviewResult, Attrs{AttrRound: "two"}},
		{"EA-2_round_zero", EventReviewResult, Attrs{AttrRound: "0"}},
		{"EA-2_empty_head", EventReviewResult, Attrs{AttrHead: ""}},
		{"SF-9_negative_slots", EventCapacityChanged, Attrs{AttrSlots: "-1"}},
		{"SF-9_reachable_maybe", EventCapacityChanged, Attrs{AttrReachable: "maybe"}},
		{"SF-9_empty_host", EventCapacityChanged, Attrs{AttrHost: ""}},
		{"EA-2_type_without_attrs", EventMerged, Attrs{AttrKind: "fix"}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.attrs.Encode(tc.typ); !errors.Is(err, ErrInvalidAttrs) {
				t.Errorf("Encode(%s, %v) error = %v, want ErrInvalidAttrs", tc.typ, tc.attrs, err)
			}
		})
	}
	t.Run("EA-2_stored_garbage_is_an_error", func(t *testing.T) {
		for _, raw := range []string{`{`, `[]`, `{"kind":"nap"}`, `{"colour":"red"}`} {
			if _, err := ParseAttrs(EventWorkerNudged, raw); !errors.Is(err, ErrInvalidAttrs) {
				t.Errorf("ParseAttrs(%q) error = %v, want ErrInvalidAttrs", raw, err)
			}
		}
	})
	t.Run("EA-1_empty_is_no_attrs", func(t *testing.T) {
		got, err := ParseAttrs(EventWorkerNudged, "")
		if err != nil || got != nil {
			t.Errorf("ParseAttrs(\"\") = %v, %v; want nil", got, err)
		}
	})
}

// TestQuestionClass: acknowledge-only questions are artefacts, every other question is real (SCENARIOS EA-5).
func TestQuestionClass(t *testing.T) {
	for _, k := range AllQuestionKinds {
		want := QuestionReal
		if k == QuestionStalled || k == QuestionParked || k == QuestionLearn || k == QuestionBudget {
			want = QuestionArtefact
		}
		t.Run("EA-5_"+string(k), func(t *testing.T) {
			if got := k.Class(); got != want {
				t.Errorf("%s.Class() = %q, want %q", k, got, want)
			}
		})
	}
}

// TestAnswererAttr: the answerer of a question maps onto the attrs vocabulary (SCENARIOS EA-5).
func TestAnswererAttr(t *testing.T) {
	want := map[AnsweredBy]Answerer{
		AnsweredByOwner: AnswererOwner, AnsweredByPane: AnswererOrchestrator, AnsweredByFanin: AnswererAuto,
	}
	for by, w := range want {
		t.Run("EA-5_"+string(by), func(t *testing.T) {
			if got := by.Answerer(); got != w {
				t.Errorf("%s.Answerer() = %q, want %q", by, got, w)
			}
		})
	}
}

// TestRedVerdictLine: a red verdict renders as a red line, not as green (SCENARIOS EA-3).
func TestRedVerdictLine(t *testing.T) {
	v := GateVerdict{State: VerdictRed, PR: 7, Summary: "CI failed"}
	if got, want := v.Line(), "red #7: CI failed"; got != want {
		t.Errorf("Line() = %q, want %q", got, want)
	}
}
