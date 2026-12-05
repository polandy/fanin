package notify

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	relayTask     = "t-1"
	readyAllGreen = "PR #7 is ready for your go: all green"
	holdABC       = "abc"
)

func readyEvent(detail string, attrs model.Attrs) model.Event {
	return model.Event{Type: model.EventGateVerdict, Project: "p", TaskID: relayTask, Detail: detail, Attrs: attrs}
}

func holdEvent(typ model.EventType, detail string, attrs model.Attrs) model.Event {
	return model.Event{Type: typ, Project: "p", TaskID: relayTask, Detail: detail, Attrs: attrs}
}

// TestRelayReadsAttrs: the relay words a note from the typed attrs; a reworded detail changes nothing (SCENARIOS
// EA-7, EA-8).
func TestRelayReadsAttrs(t *testing.T) {
	ready := model.Attrs{model.AttrVerdict: string(model.VerdictGreen), model.AttrReady: model.AttrTrue,
		model.AttrPR: "7", model.AttrSummary: "all green"}
	for _, tc := range []struct {
		name string
		ev   model.Event
		want string
	}{
		{"EA-7_ready_verdict_text_comes_from_attrs", readyEvent(`{"pr":7}`, ready), readyAllGreen},
		{"EA-7_a_reworded_detail_does_not_change_the_ready_note", readyEvent("whatever else", ready),
			readyAllGreen},
		{"EA-8_hold_set_text_comes_from_attrs", holdEvent(model.EventHoldSet, "reworded", model.Attrs{
			model.AttrHoldKind: string(model.HoldCI), model.AttrHoldID: "h1", model.AttrReason: "main red"}),
			"ci hold set: main red"},
		{"EA-8_hold_lifted_text_comes_from_attrs", holdEvent(model.EventHoldLifted, "reworded", model.Attrs{
			model.AttrHoldKind: string(model.HoldMerge), model.AttrHoldID: "h1", model.AttrReason: "fixed"}),
			"merge hold lifted: fixed"},
		{"EA-8_hold_lifted_without_a_reason_has_none", holdEvent(model.EventHoldLifted, "reworded", model.Attrs{
			model.AttrHoldKind: string(model.HoldMerge), model.AttrHoldID: "h1"}), "merge hold lifted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, ok, err := (&Relay{}).note(t.Context(), tc.ev)
			if err != nil || !ok {
				t.Fatalf("note = %+v, %v, %v; want a note", n, ok, err)
			}
			if n.Text != tc.want {
				t.Errorf("text = %q, want %q", n.Text, tc.want)
			}
		})
	}
	t.Run("EA-8_the_hold_key_comes_from_the_attr_id", func(t *testing.T) {
		n, _, err := (&Relay{}).note(t.Context(), holdEvent(model.EventHoldSet, "x", model.Attrs{
			model.AttrHoldKind: string(model.HoldCI), model.AttrHoldID: "h1"}))
		if err != nil || n.Key != "hold/p/h1" {
			t.Errorf("key = %q, %v; want hold/p/h1", n.Key, err)
		}
	})
	t.Run("EA-7_a_green_verdict_that_is_not_ready_adds_no_note", func(t *testing.T) {
		_, ok, err := (&Relay{}).note(t.Context(), readyEvent("ready #7: x", model.Attrs{
			model.AttrVerdict: string(model.VerdictGreen)}))
		if err != nil || ok {
			t.Errorf("note ok = %v, %v; want no note", ok, err)
		}
	})
}

// TestRelayLegacyDetail: an event without attrs goes through the legacy parse of its detail (SCENARIOS EA-10).
func TestRelayLegacyDetail(t *testing.T) {
	t.Run("EA-10_ready_verdict_without_attrs_is_parsed_from_detail", func(t *testing.T) {
		n, ok, err := (&Relay{}).note(t.Context(), readyEvent(model.ReadyVerdictPrefix+"#7: all green", nil))
		if err != nil || !ok || n.Text != readyAllGreen {
			t.Errorf("note = %+v, %v, %v", n, ok, err)
		}
	})
	t.Run("EA-10_ready_verdict_without_attrs_and_prefix_adds_no_note", func(t *testing.T) {
		if _, ok, err := (&Relay{}).note(t.Context(), readyEvent("red #7: ci", nil)); err != nil || ok {
			t.Errorf("ok = %v, %v; want no note", ok, err)
		}
	})
	t.Run("EA-10_legacyReady_splits_the_reference_and_the_verdict", func(t *testing.T) {
		ref, verdict, ok := legacyReady(model.ReadyVerdictPrefix + "#7: all: green")
		if !ok || ref != "#7" || verdict != "all: green" {
			t.Errorf("legacyReady = %q, %q, %v", ref, verdict, ok)
		}
	})
	t.Run("EA-10_legacyHold_reads_kind_id_and_reason", func(t *testing.T) {
		for _, tc := range []struct {
			ev                 model.Event
			kind, id, reasonIs string
		}{
			{holdEvent(model.EventHoldSet, "ci hold abc: main red", nil), "ci", holdABC, "main red"},
			{holdEvent(model.EventHoldLifted, "ci hold abc lifted: fixed", nil), "ci", holdABC, "fixed"},
			{holdEvent(model.EventHoldLifted, "ci hold abc lifted", nil), "ci", holdABC, ""},
		} {
			kind, id, reason := legacyHold(tc.ev)
			if kind != tc.kind || id != tc.id || reason != tc.reasonIs {
				t.Errorf("legacyHold(%q) = %q, %q, %q", tc.ev.Detail, kind, id, reason)
			}
		}
	})
	t.Run("EA-10_hold_without_attrs_goes_through_the_legacy_parse", func(t *testing.T) {
		n, ok, err := (&Relay{}).note(t.Context(), holdEvent(model.EventHoldSet, "ci hold abc: main red", nil))
		want := Note{Project: "p", TaskID: relayTask, Text: "ci hold set: main red", Priority: PriorityHigh,
			Key: "hold/p/abc", State: stateHoldSet}
		if err != nil || !ok {
			t.Fatalf("note = %v, %v", ok, err)
		}
		if diff := cmp.Diff(want, n); diff != "" {
			t.Errorf("note (-want +got):\n%s", diff)
		}
	})
}

// TestRelayMalformedAttrs: a malformed attr is an error, never a zero value (SCENARIOS EA-11).
func TestRelayMalformedAttrs(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   model.Event
	}{
		{"EA-11_a_ready_verdict_with_a_non_numeric_pr", readyEvent("x", model.Attrs{model.AttrReady: model.AttrTrue,
			model.AttrPR: "seven"})},
		{"EA-11_a_ready_verdict_without_a_pr", readyEvent("x", model.Attrs{model.AttrReady: model.AttrTrue})},
		{"EA-11_a_ready_verdict_with_pr_zero", readyEvent("x", model.Attrs{model.AttrReady: model.AttrTrue,
			model.AttrPR: "0"})},
		{"EA-11_a_hold_without_an_id", holdEvent(model.EventHoldSet, "ci hold abc: x", model.Attrs{
			model.AttrHoldKind: string(model.HoldCI)})},
		{"EA-11_a_hold_without_a_kind", holdEvent(model.EventHoldLifted, "ci hold abc lifted", model.Attrs{
			model.AttrHoldID: holdABC})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ok, err := (&Relay{}).note(t.Context(), tc.ev)
			if !errors.Is(err, model.ErrInvalidAttrs) || ok {
				t.Errorf("note ok = %v, err = %v; want model.ErrInvalidAttrs", ok, err)
			}
		})
	}
}
