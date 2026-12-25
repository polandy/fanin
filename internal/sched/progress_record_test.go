package sched

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// The notes of the progress record tests.
const (
	noteLint = "verify: lint"
	notePass = "verify: pass"
	stepTest = "test"
)

// note writes one progress note of run into its record, the way report.Service does for a working run.
func (h *harness) note(run model.Run, detail string, attrs model.Attrs) {
	h.t.Helper()
	err := h.st.Quiet(h.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.NoteProgress(ctx, run, projAlpha, detail, attrs)
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

// progressNote is one note of a run: its detail and its verify attrs.
type progressNote struct {
	detail string
	attrs  model.Attrs
}

// handoverNotes is a run's notes with a failed verify step, a pass that clears an earlier one and a plain last note.
var handoverNotes = []progressNote{
	{noteLint, model.Attrs{model.AttrVerifyStep: verifyLint}},
	{verifyFail, model.Attrs{model.AttrVerifyOutcome: string(faninmcp.OutcomeFail)}},
	{noteLint, model.Attrs{model.AttrVerifyStep: verifyLint}},
	{notePass, model.Attrs{model.AttrVerifyOutcome: string(faninmcp.OutcomePass)}},
	{"verify: test", model.Attrs{model.AttrVerifyStep: stepTest}},
	{"verify: timeout", model.Attrs{model.AttrVerifyOutcome: string(faninmcp.OutcomeTimeout)}},
	{"verify: build", nil},
	{"waiting on CI", nil},
}

// handoverOf writes notes for the first run of a1 as events or as its record and returns the run's handover.
func handoverOf(t *testing.T, asEvents bool, notes []progressNote) prompt.Handover {
	t.Helper()
	h := newHarness(t, testConfig())
	h.start()
	run := h.startOwner("a1")
	for _, n := range notes {
		if !asEvents {
			h.note(run, n.detail, n.attrs)
			continue
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "a1",
				RunID: run.ID, Detail: n.detail, Attrs: n.attrs})
			return err
		})
	}
	var (
		ho  prompt.Handover
		err error
	)
	h.onLoop(func(ctx context.Context) { ho, err = h.s.handover(ctx, h.run(run.ID), "budget") })
	if err != nil {
		t.Fatal(err)
	}
	return ho
}

// see SCENARIOS RP-35, EA-9, EA-14
func TestHandoverFromTheProgressRecord(t *testing.T) {
	parallel(t)
	t.Run("RP-35_a_new_shape_run_hands_over_what_an_events_only_run_does", func(t *testing.T) {
		events, record := handoverOf(t, true, handoverNotes), handoverOf(t, false, handoverNotes)
		if diff := cmp.Diff(events, record); diff != "" {
			t.Errorf("handover (-events only +record):\n%s", diff)
		}
		if record.State != "waiting on CI" || record.FailedStep == "" {
			t.Errorf("handover = %+v, want the last note and the timed-out step", record)
		}
	})

	t.Run("RP-35_notes_after_events_hand_over_the_newest_note", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "a1",
				RunID: run.ID, Detail: verifyFail, Attrs: model.Attrs{model.AttrVerifyOutcome: string(faninmcp.OutcomeFail)}})
			return err
		})
		h.note(run, "after the upgrade", nil)
		var (
			ho  prompt.Handover
			err error
		)
		h.onLoop(func(ctx context.Context) { ho, err = h.s.handover(ctx, h.run(run.ID), "budget") })
		if err != nil || ho.State != "after the upgrade" {
			t.Errorf("handover = %+v, %v; want the record's note", ho, err)
		}
		pass, err := h.s.verifyPassed(t.Context(), h.run(run.ID))
		if err != nil || pass {
			t.Errorf("verifyPassed = %t, %v; want false from the event's fail", pass, err)
		}
	})
}

// see SCENARIOS OB-16
func TestProgressRecordIsActivity(t *testing.T) {
	parallel(t)
	t.Run("OB-16_a_run_that_only_sends_notes_is_not_stalled", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		for range 3 {
			h.advance(stallAfter / 2)
			h.note(run, "verify: test", model.Attrs{model.AttrVerifyStep: stepTest})
		}
		h.advance(stallAfter / 2)
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Fatalf("run = %s with %d stalls, want working with none: a note is activity", got.State,
				got.Budget.Stalls)
		}
		if due, ok := h.timers("a1")[TimerStall]; !ok || !due.After(h.clk.Now()) {
			t.Errorf("stall timer = %v (armed %t), want one after %v", due, ok, h.clk.Now())
		}
	})
}
