package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	verifyLint = "lint"
	verifyPass = "pass"
)

func verifyEvent(detail string, attrs model.Attrs) model.Event {
	return model.Event{Type: model.EventProgress, Detail: detail, Attrs: attrs}
}

// TestVerifyProgressAttrs: the handover reads the verify step and outcome from the attrs of a progress event, not
// from its text (SCENARIOS EA-9, EA-10, EA-11).
func TestVerifyProgressAttrs(t *testing.T) {
	t.Run("EA-9_a_step_comes_from_the_attr_whatever_the_detail_says", func(t *testing.T) {
		u, ok, err := verifyProgress(verifyEvent("reworded", model.Attrs{model.AttrVerifyStep: verifyLint}))
		if err != nil || !ok || u.step != verifyLint || u.outcome != "" {
			t.Errorf("verifyProgress = %+v, %v, %v; want step lint", u, ok, err)
		}
	})
	t.Run("EA-9_an_outcome_comes_from_the_attr_whatever_the_detail_says", func(t *testing.T) {
		u, ok, err := verifyProgress(verifyEvent("reworded", model.Attrs{model.AttrVerifyOutcome: "fail"}))
		if err != nil || !ok || u.outcome != faninmcp.OutcomeFail || u.step != "" {
			t.Errorf("verifyProgress = %+v, %v, %v; want outcome fail", u, ok, err)
		}
	})
	t.Run("EA-9_a_step_named_like_an_outcome_stays_a_step", func(t *testing.T) {
		u, ok, err := verifyProgress(verifyEvent("verify: pass", model.Attrs{model.AttrVerifyStep: verifyPass}))
		if err != nil || !ok || u.step != verifyPass || u.outcome != "" {
			t.Errorf("verifyProgress = %+v, %v, %v; want step pass", u, ok, err)
		}
	})
	t.Run("EA-9_a_progress_event_with_other_attrs_or_none_and_no_prefix_is_no_verify_note", func(t *testing.T) {
		for _, ev := range []model.Event{verifyEvent("tests green", nil), verifyEvent("tests green", model.Attrs{})} {
			if _, ok, err := verifyProgress(ev); ok || err != nil {
				t.Errorf("verifyProgress(%+v) ok = %v, %v; want none", ev, ok, err)
			}
		}
	})
	t.Run("EA-10_an_event_without_attrs_goes_through_the_legacy_parse", func(t *testing.T) {
		u, ok, err := verifyProgress(verifyEvent("verify: lint", nil))
		if err != nil || !ok || u.step != verifyLint {
			t.Errorf("verifyProgress = %+v, %v, %v; want step lint", u, ok, err)
		}
		u, ok, err = verifyProgress(verifyEvent("verify: timeout", nil))
		if err != nil || !ok || u.outcome != faninmcp.OutcomeTimeout {
			t.Errorf("verifyProgress = %+v, %v, %v; want outcome timeout", u, ok, err)
		}
	})
	t.Run("EA-10_legacyVerifyProgress_cuts_the_prefix", func(t *testing.T) {
		if note, ok := legacyVerifyProgress("verify: test"); !ok || note != "test" {
			t.Errorf("legacyVerifyProgress = %q, %v", note, ok)
		}
		if _, ok := legacyVerifyProgress("tests green"); ok {
			t.Error("legacyVerifyProgress took a note without the prefix")
		}
	})
	for _, tc := range []struct {
		name  string
		attrs model.Attrs
	}{
		{"EA-11_an_unknown_outcome", model.Attrs{model.AttrVerifyOutcome: "maybe"}},
		{"EA-11_both_a_step_and_an_outcome", model.Attrs{model.AttrVerifyStep: verifyLint, model.AttrVerifyOutcome: verifyPass}},
	} {
		t.Run(tc.name+"_is_an_error", func(t *testing.T) {
			if _, ok, err := verifyProgress(verifyEvent("verify: x", tc.attrs)); ok || !errors.Is(err, model.ErrInvalidAttrs) {
				t.Errorf("verifyProgress ok = %v, err = %v; want model.ErrInvalidAttrs", ok, err)
			}
		})
	}
}

// TestHandoverReadsVerifyAttrs: the next prompt names the failed step from attrs even when the detail is reworded
// (SCENARIOS EA-9).
func TestHandoverReadsVerifyAttrs(t *testing.T) {
	t.Run("EA-9_the_failed_step_in_the_next_prompt_comes_from_attrs", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		for _, a := range []model.Attrs{{model.AttrVerifyStep: verifyLint}, {model.AttrVerifyStep: "test"},
			{model.AttrVerifyOutcome: string(faninmcp.OutcomeFail)}} {
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "a1",
					RunID: run.ID, Detail: "reworded", Attrs: a})
				return err
			})
		}
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got, want := h.startSpec(AgentName("a1", 2)).Prompt, fmt.Sprintf(failedStep, "test", faninmcp.OutcomeFail); !strings.Contains(got, want) {
			t.Errorf("next prompt lacks %q:\n%s", want, got)
		}
	})
}

// TestHandoverKeepsItsTail: the handover carries the last lines of the run's tail although the ended run keeps
// only those lines (SCENARIOS SQ-34).
func TestHandoverKeepsItsTail(t *testing.T) {
	t.Run("SQ-34_the_next_prompt_carries_the_tail_lines_the_ended_run_kept", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		lines := make([]string, 100)
		for i := range lines {
			lines[i] = fmt.Sprintf("pane-line-%03d", i+1)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunTail(ctx, run.ID, strings.Join(lines, "\n"))
		})
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		prompt := h.startSpec(AgentName("a1", 2)).Prompt
		if !strings.Contains(prompt, lines[99]) || !strings.Contains(prompt, lines[100-HandoverTailLines]) ||
			strings.Contains(prompt, lines[100-HandoverTailLines-1]) {
			t.Errorf("next prompt does not carry exactly the last %d tail lines:\n%s", HandoverTailLines, prompt)
		}
		got := h.run(run.ID)
		if got.State != model.RunRolledOver || strings.Count(got.Tail, "\n")+1 != HandoverTailLines {
			t.Errorf("ended run = %v with %d tail lines; want rolled_over with %d", got.State,
				strings.Count(got.Tail, "\n")+1, HandoverTailLines)
		}
	})
}
