package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// liftedDetails lists the details of every hold_lifted event.
func (r *mergeRig) liftedDetails() []string {
	r.t.Helper()
	evs, err := r.st.EventsAfter(r.t.Context(), 0, 10_000)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventHoldLifted {
			out = append(out, ev.Detail)
		}
	}
	return out
}

// see SCENARIOS GH-92
func TestBrokenGateHoldLift(t *testing.T) {
	parallel(t)
	setStop := func(r *mergeRig, reason string) string {
		var id string
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			var err error
			id, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldStop, Reason: reason})
			return err
		})
		return id
	}

	t.Run("GH-92_a_green_gate_of_the_PR_lifts_its_broken_gate_hold_and_the_PR_merges", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		id := setStop(r, BrokenGateReason+"#42: review failed 3 of 3 times")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
		want := "stop hold " + id + " lifted: " + BrokenGateLiftedNote
		if got := r.liftedDetails(); len(got) == 0 || !strings.HasPrefix(got[0], want) {
			t.Errorf("hold_lifted = %q, want first starting %q", got, want)
		}
	})

	for _, tc := range []struct{ name, reason string }{
		{"GH-92_an_owner_set_stop_hold_stays_on_a_green_gate", "owner stop"},
		{"GH-92_a_broken_gate_hold_of_another_PR_stays_on_a_green_gate", BrokenGateReason + "#7: unposted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMergeRig(t, mergeConfig())
			r.start()
			run := r.startPR("a1", "")
			id := setStop(r, tc.reason)
			r.report(run, donePR)
			r.until(r.hasEvent("a1", model.EventMergeHeld))
			r.noMerge()
			hs := r.holds()
			if len(hs) != 1 || hs[0].ID != id || hs[0].Kind != model.HoldStop || hs[0].Reason != tc.reason {
				t.Errorf("holds = %+v, want only stop hold %s %q", hs, id, tc.reason)
			}
			if got := r.liftedDetails(); len(got) != 0 {
				t.Errorf("hold_lifted = %q, want none", got)
			}
		})
	}
}
