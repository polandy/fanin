package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestSC51ReportEventKeepsThePR: a report's event names its PR and branch, which a later report of the run does not take away
// (SCENARIOS SC-51, SC-53).
func TestSC51ReportEventKeepsThePR(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1}); err != nil {
			return err
		}
		if err := tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultDonePR, PR: 42}); err != nil {
			return err
		}
		if err := tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultNothing, Text: "no change"}); err != nil {
			return err
		}
		return tx.SetLateResult(ctx, "r1", model.Result{Kind: model.ResultPushed, Branch: "feat/b"})
	})
	evs, err := s.Events(t.Context(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	var got []model.Attrs
	for _, ev := range evs {
		if ev.Type == model.EventResultReported || ev.Type == model.EventLateResult {
			got = append(got, ev.Attrs)
		}
	}
	if d := cmp.Diff([]model.Attrs{{model.AttrPR: "42"}, nil, {"branch": "feat/b"}}, got); d != "" {
		t.Errorf("report attrs (-want +got):\n%s", d)
	}
}
