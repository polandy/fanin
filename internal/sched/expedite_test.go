package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const expediteWhy = "unblocks the release"

type noDeliver struct{}

func (noDeliver) Deliver(context.Context, owner.Delivery) error { return nil }

func TestExpediteStartsAtOnce(t *testing.T) {
	parallel(t)
	t.Run("OA-32_an_expedited_task_bypasses_max_active_prs_and_spawns", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskGating)
		h.addTask(ownerTask("a2"))
		h.start()
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Fatalf("a2 runs = %d, want none while a1 holds PR #%d active", len(runs), heldPR)
		}
		if err := owner.New(h.st, noDeliver{}, nil).Expedite(h.t.Context(), "a2", expediteWhy); err != nil {
			t.Fatal(err)
		}
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if n := len(h.rt.starts()); n != 1 {
			t.Errorf("starts = %d, want the expedited task's worker", n)
		}
	})
	t.Run("OA-32_an_expedited_task_does_not_pass_a_merge_hold", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a2"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldStop, Reason: "stop"})
			return err
		})
		h.start()
		if err := owner.New(h.st, noDeliver{}, nil).Expedite(h.t.Context(), "a2", expediteWhy); err != nil {
			t.Fatal(err)
		}
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none under a stop hold", len(runs))
		}
	})
}
