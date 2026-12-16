package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	tcSonnet = "sonnet"
	tcRun2   = "t1-2"
)

// TestTokenCostFactsSF48: see SCENARIOS SF-48. A task with two runs on two models keeps its tokens by model, fix
// rounds and merged diff size in task_facts, a task without a ledger keeps none, and a rebuild gives the same rows.
func TestTokenCostFactsSF48(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	createTasks(t, s, "t1", "t2")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for i, id := range []model.RunID{statsRunID, tcRun2} {
			if err := tx.CreateRun(ctx, model.Run{ID: id, TaskID: "t1", Number: i + 1, Worker: model.Worker{Host: "h1"}}); err != nil {
				return err
			}
		}
		for _, u := range []model.TokenUsage{
			{RunID: statsRunID, Model: usageModelB, Phase: model.PhaseImplementation, TokenCount: model.TokenCount{Input: 100}},
			{RunID: tcRun2, Model: usageModelB, Phase: model.PhaseImplementation, TokenCount: model.TokenCount{Input: 60}},
			{RunID: tcRun2, Model: tcSonnet, Phase: model.PhaseFix, TokenCount: model.TokenCount{Input: 40}},
		} {
			u.Project, u.TaskID, u.Label = project, "t1", "l"
			if err := tx.AddTokenUsage(ctx, u); err != nil {
				return err
			}
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: project, TaskID: "t1", RunID: tcRun2,
			Attrs: model.Attrs{model.AttrKind: string(model.NudgeKindFix)}}); err != nil {
			return err
		}
		for _, id := range []model.TaskID{"t1", "t2"} {
			attrs := model.Attrs{}
			if id == "t1" {
				attrs[model.AttrDiffLines] = "55"
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: id, Attrs: attrs}); err != nil {
				return err
			}
		}
		return nil
	})
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	read := func() (model.TaskFacts, model.TaskFacts) {
		t.Helper()
		var out [2]model.TaskFacts
		for i, id := range []model.TaskID{"t1", "t2"} {
			f, ok, err := s.TaskFacts(ctx, id)
			if err != nil || !ok {
				t.Fatalf("TaskFacts(%s) = %v, %v", id, ok, err)
			}
			out[i] = f
		}
		return out[0], out[1]
	}
	t1, t2 := read()
	if want := map[string]int64{usageModelB: 160, tcSonnet: 40}; cmp.Diff(want, t1.ModelTokens) != "" || t1.FixRounds != 1 || t1.DiffLines != 55 {
		t.Errorf("t1 = %v, %d fix rounds, %d lines; want %v, 1, 55", t1.ModelTokens, t1.FixRounds, t1.DiffLines, want)
	}
	if t2.ModelTokens != nil || t2.DiffLines != model.DiffLinesUnknown {
		t.Errorf("t2 = %v, %d lines; want no tokens and an unknown diff", t2.ModelTokens, t2.DiffLines)
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	r1, r2 := read()
	if d := cmp.Diff([]model.TaskFacts{t1, t2}, []model.TaskFacts{r1, r2}); d != "" {
		t.Errorf("a rebuild changed the facts (-update +rebuild):\n%s", d)
	}
}
