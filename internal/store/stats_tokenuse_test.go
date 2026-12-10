package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestRebuildTokenUse covers SCENARIOS SF-43: a task with several runs on mixed models and a task without token
// data keep the same facts after a rebuild, and the query sums the runs.
const (
	tuRun1  = "t1-1"
	tuRun2  = "t1-2"
	tuRun3  = "t2-1"
	tuLabel = "impl"
)

func TestRebuildTokenUse(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	createTasks(t, s, "t1", "t2")
	clk.Advance(time1m)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, id := range []model.TaskID{"t1", "t2"} {
			if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
				return err
			}
		}
		for _, r := range []model.Run{{ID: tuRun1, TaskID: "t1", Number: 1}, {ID: tuRun2, TaskID: "t1", Number: 2},
			{ID: tuRun3, TaskID: "t2", Number: 1}} {
			r.Worker = model.Worker{Host: "h1"}
			if err := tx.CreateRun(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	clk.Advance(time1m)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, u := range []struct {
			RunID model.RunID
			Model string
			Input int64
		}{
			{RunID: tuRun1, Model: "claude-opus-5-5", Input: 1000},
			{RunID: tuRun2, Model: "claude-sonnet-5-5", Input: 200},
		} {
			if err := tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: "t1", RunID: u.RunID, Model: u.Model,
				Phase: model.PhaseImplementation, Label: tuLabel, TokenCount: model.TokenCount{Input: u.Input}}); err != nil {
				return err
			}
		}
		for id, attrs := range map[model.TaskID]model.Attrs{"t1": {model.AttrDiffLines: "30"}, "t2": nil} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: id, Attrs: attrs}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, id, model.TaskGating, ""); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, id, model.TaskDone, ""); err != nil {
				return err
			}
		}
		return nil
	})
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	read := func() map[model.TaskID]model.TaskFacts {
		d, err := s.StatsData(ctx, t0.Add(-time1m), clk.Now().Add(time1m))
		if err != nil {
			t.Fatal(err)
		}
		out := map[model.TaskID]model.TaskFacts{}
		for _, f := range d.Tasks {
			out[f.TaskID] = f
		}
		return out
	}
	updated := read()
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(updated, read()); diff != "" {
		t.Errorf("facts after a rebuild differ (-update +rebuild):\n%s", diff)
	}
	got := read()
	if f := got["t1"]; f.BillableTokens != 1200 || f.Model != "claude-opus-5-5" || f.DiffLines != 30 || f.FixRounds != 0 {
		t.Errorf("t1 facts = tokens %d, model %q, diff %d, fix rounds %d; want 1200, opus, 30, 0", f.BillableTokens, f.Model,
			f.DiffLines, f.FixRounds)
	}
	if f := got["t2"]; f.BillableTokens != 0 || f.Model != "" || f.DiffLines != model.DiffUnknown {
		t.Errorf("t2 facts = tokens %d, model %q, diff %d; want none and an unknown diff", f.BillableTokens, f.Model, f.DiffLines)
	}
}
