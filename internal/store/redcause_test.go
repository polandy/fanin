package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// rcGate is the gate the red-cause store tests record.
const rcGate = "github"

// TestRC2RedCauses reads the red verdicts of the window (from, to], per project or for all, with the stored cause or
// the one derived for an old verdict; green verdicts and other events are left out (SCENARIOS RC-1, RC-2).
func TestRC2RedCauses(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	start := clk.Now()
	oldRed, err := model.GateVerdict{Gate: rcGate, State: model.VerdictRed, PR: 3, Red: []string{"coverage"},
		Summary: "RED: failed: coverage", At: start}.Detail()
	if err != nil {
		t.Fatal(err)
	}
	add := func(p string, ev model.Event) {
		t.Helper()
		ev.Project = p
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, ev)
			return err
		})
		clk.Advance(time.Hour)
	}
	red := func(c model.RedCause) model.Event {
		return model.Event{Type: model.EventGateVerdict, TaskID: "a1", Attrs: model.Attrs{
			model.AttrVerdict: string(model.VerdictRed), model.AttrReason: string(model.ReasonCIRed),
			model.AttrRedCause: string(c)}}
	}
	add(project, red(model.RedLint)) // at start: outside (start, ...]
	add(project, red(model.RedScope))
	add(project, model.Event{Type: model.EventGateVerdict, TaskID: "a1", Detail: oldRed})
	add(project, model.Event{Type: model.EventGateVerdict, TaskID: "a1",
		Attrs: model.Attrs{model.AttrVerdict: string(model.VerdictGreen)}})
	add(project, model.Event{Type: model.EventWorkerNudged, TaskID: "a1", Detail: "nudge-fix"})
	add("beta", red(model.RedInfra))
	end := clk.Now()
	clk.Advance(time.Minute)
	add(project, red(model.RedE2E)) // after to

	got, err := s.RedCauses(ctx, project, start, end)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.RedCauseRow{
		{TaskID: "a1", Project: project, Cause: model.RedScope, At: start.Add(time.Hour)},
		{TaskID: "a1", Project: project, Cause: model.RedCoverage, At: start.Add(2 * time.Hour)},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("RedCauses(%s) (-want +got):\n%s", project, diff)
	}
	all, err := s.RedCauses(ctx, "", start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[2].Project != "beta" || all[2].Cause != model.RedInfra {
		t.Errorf("RedCauses(all) = %v; want the two of %s and beta's infra", all, project)
	}
	if none, err := s.RedCauses(ctx, "gamma", start, end); err != nil || len(none) != 0 {
		t.Errorf("RedCauses(gamma) = %v, %v; want none", none, err)
	}
}

// TestRC2RedCausesClosedStore: an unreadable store is an error, never an empty history.
func TestRC2RedCausesClosedStore(t *testing.T) {
	s, clk := newStore(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedCauses(context.Background(), project, clk.Now().Add(-time.Hour), clk.Now()); err == nil {
		t.Error("RedCauses on a closed store = nil error, want one")
	}
}
