package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// handNote appends an owner_note to task a1.
func (h *harness) handNote(text string) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerNote, Project: projAlpha, TaskID: "a1", Detail: text})
		return err
	})
}

// promptOf is the prompt the next run of task a1 would get.
func (h *harness) promptOf() string {
	h.t.Helper()
	var out string
	var err error
	h.onLoop(func(ctx context.Context) {
		var spec runtime.RunSpec
		spec, err = h.specFor(ctx, ownerTask("a1"))
		out = spec.Prompt
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func TestOwnerNotePrompt(t *testing.T) {
	t.Run("OA-100_the_note_reaches_exactly_the_next_runs_prompt", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a1"))
		h.start()
		if got := h.promptOf(); strings.Contains(got, prompt.OwnerNoteHeading) {
			t.Errorf("prompt without a note has the %q block:\n%s", prompt.OwnerNoteHeading, got)
		}
		h.handNote("the root cause is the screenshots hint")
		if got := h.promptOf(); !strings.Contains(got, prompt.OwnerNoteHeading+"\n") ||
			!strings.Contains(got, "the root cause is the screenshots hint") {
			t.Errorf("next prompt lacks the note:\n%s", got)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, Slot: 2,
				Worker: model.Worker{Pane: "p1"}})
		})
		if got := h.promptOf(); strings.Contains(got, "screenshots hint") {
			t.Errorf("the run after the note's run repeats it:\n%s", got)
		}
		h.handNote("a test stub is wrong")
		got := h.promptOf()
		if !strings.Contains(got, "a test stub is wrong") || strings.Contains(got, "screenshots hint") {
			t.Errorf("third prompt = %s\nwant only the newer note", got)
		}
	})
	t.Run("OA-100_a_run_whose_spawn_failed_does_not_consume_the_note", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a1"))
		h.start()
		h.handNote("the root cause is the screenshots hint")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, Slot: 2})
		})
		if got := h.promptOf(); !strings.Contains(got, "screenshots hint") {
			t.Errorf("prompt after a run that never got a worker lacks the note:\n%s", got)
		}
	})
}
