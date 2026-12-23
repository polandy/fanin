package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	causeTask  = "c-1"
	causeOther = "c-2"
	retryLabel = "Retry gate"
	retrySlug  = "retry-gate"
	resumeSlug = "resume"
)

// seedCauseTask creates a task with labels in project p.
func seedCauseTask(t *testing.T, s *Store, id model.TaskID, project string, labels ...string) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: id, Project: project, Title: "x", Shape: model.ShapePR, Labels: labels})
	})
}

func seedCauseEvent(t *testing.T, s *Store, typ model.EventType, project string, id model.TaskID, attrs model.Attrs) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: project, TaskID: id, Attrs: attrs})
		return err
	})
}

// TestStatsCausesSF89: see SCENARIOS SF-89. Distinct tasks and events per key, learn tasks and unlabelled answers
// left out, the window (from, to].
func TestStatsCausesSF89(t *testing.T) {
	ctx := context.Background()
	red := model.Attrs{model.AttrVerdict: string(model.VerdictRed), model.AttrRedCause: string(model.RedLint)}
	s, clk := newStore(t)
	seedCauseTask(t, s, causeTask, "p")
	seedCauseTask(t, s, causeOther, "q")
	seedCauseTask(t, s, "learn-1", "p", model.LabelLearn)
	seedCauseTask(t, s, "learn-2", "p", model.LabelLearnFix)
	start := clk.Now()
	seedCauseEvent(t, s, model.EventGateVerdict, "p", causeTask, red)
	clk.Advance(time.Hour)
	mid := clk.Now()
	clk.Advance(time.Hour)
	for range 3 {
		seedCauseEvent(t, s, model.EventGateVerdict, "p", causeTask, red)
	}
	seedCauseEvent(t, s, model.EventGateVerdict, "p", "learn-1", red)
	seedCauseEvent(t, s, model.EventGateVerdict, "p", "learn-2", red)
	seedCauseEvent(t, s, model.EventGateVerdict, "q", causeOther, model.Attrs{model.AttrVerdict: string(model.VerdictGreen)})
	seedCauseEvent(t, s, model.EventOwnerIntervened, "q", causeOther, model.Attrs{model.AttrKind: model.InterventionHoldLift})
	seedCauseEvent(t, s, model.EventOwnerIntervened, "p", "", model.Attrs{model.AttrKind: model.InterventionHoldAdd})
	seedCauseEvent(t, s, model.EventQuestionAnswered, "p", causeTask, model.Attrs{model.AttrCause: string(model.QuestionStuck)})
	answered := clk.Now()
	seedCauseEvent(t, s, model.EventQuestionAnswered, "p", causeTask,
		model.Attrs{model.AttrCause: string(model.QuestionStuck), model.AttrAnswer: resumeSlug})
	end := clk.Now()
	mustUpdate(t, s)

	all := []CauseCountWant{
		{"answer:stuck:resume", 1, 1}, {"owner:" + model.InterventionHoldLift, 1, 1}, {"red:lint", 1, 3},
	}
	for _, tc := range []struct {
		name, project string
		from, to      time.Time
		want          []CauseCountWant
		gated         int
	}{
		{"all projects", "", mid, end, all, 2},
		{"one project", "p", mid, end, []CauseCountWant{all[0], all[2]}, 1},
		{"the window before", "", start.Add(-time.Second), mid, []CauseCountWant{{"red:lint", 1, 1}}, 1},
	} {
		t.Run("SF-89_"+tc.name, func(t *testing.T) {
			got, err := s.StatsCauses(ctx, tc.project, tc.from, tc.to)
			if err != nil {
				t.Fatal(err)
			}
			var counts []CauseCountWant
			for _, c := range got.Counts {
				counts = append(counts, CauseCountWant{c.Key, c.Tasks, c.Events})
			}
			if d := cmp.Diff(tc.want, counts); d != "" || got.Gated != tc.gated {
				t.Errorf("gated %d, want %d; counts (-want +got):\n%s", got.Gated, tc.gated, d)
			}
			if !got.Oldest.Equal(start) || !got.AnswersFrom.Equal(answered) {
				t.Errorf("oldest %v, answers from %v; want %v and %v", got.Oldest, got.AnswersFrom, start, answered)
			}
		})
	}
	t.Run("SF-89_closed_database_is_an_error", func(t *testing.T) {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if got, err := s.StatsCauses(ctx, "", mid, end); err == nil {
			t.Errorf("StatsCauses on a closed database = %+v, want an error", got)
		}
	})
}

// CauseCountWant is a comparable count of the test.
type CauseCountWant struct {
	Key           string
	Tasks, Events int
}

// TestStatsCausesEmptySF89: see SCENARIOS SF-89. A store without events has no oldest event and no answers.
func TestStatsCausesEmptySF89(t *testing.T) {
	s, clk := newStore(t)
	got, err := s.StatsCauses(context.Background(), "", clk.Now().Add(-time.Hour), clk.Now())
	if err != nil || len(got.Counts) != 0 || got.Gated != 0 || !got.Oldest.IsZero() || !got.AnswersFrom.IsZero() {
		t.Errorf("StatsCauses = %+v, %v; want nothing", got, err)
	}
}

// TestAnswerAttrEA16: see SCENARIOS EA-16. A chosen option is recorded as its slug, the owner's free text as text and a
// close that names no option as nothing.
func TestAnswerAttrEA16(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, answer string
		by           model.AnsweredBy
		want         string
	}{
		{"an owner option", retryLabel, model.AnsweredByOwner, retrySlug},
		{"an owner option with typed text", "Retry gate: after the fix", model.AnsweredByOwner, retrySlug},
		{"a self-help option", retryLabel, model.AnsweredByFanin, retrySlug},
		{"owner free text", "do something else", model.AnsweredByOwner, "text"},
		{"a moved-on close", "the task moved on", model.AnsweredByFanin, ""},
		{"answered in the pane", "answered in the pane", model.AnsweredByPane, ""},
	} {
		t.Run("EA-16_"+tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			seedCauseTask(t, s, causeTask, "p")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				id, err := tx.AskQuestion(ctx, model.OwnerQuestion{ID: "q1", TaskID: causeTask, Project: "p",
					Kind: model.QuestionStuck, Cause: model.StopOther, Question: "p: stuck, what now?", AllowText: true,
					Options: []model.Option{{Label: retryLabel}, {Label: "cancel"}}})
				if err != nil {
					return err
				}
				return tx.AnswerQuestion(ctx, id, tc.answer, tc.by)
			})
			ev, err := s.LastTaskEvent(ctx, causeTask, model.EventQuestionAnswered)
			if err != nil {
				t.Fatal(err)
			}
			if got := ev.Attrs[model.AttrAnswer]; got != tc.want {
				t.Errorf("answer attr = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestStatsCausesKeptSF89: see SCENARIOS SF-89. Archiving and pruning a task take nothing from the recurring costs.
func TestStatsCausesKeptSF89(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	start := clk.Now()
	for _, id := range []string{causeTask, causeOther} {
		createTasks(t, s, id)
	}
	for _, id := range []model.TaskID{causeTask, causeOther} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, id, model.TaskRunning, "")
		})
		seedCauseEvent(t, s, model.EventGateVerdict, project, id,
			model.Attrs{model.AttrVerdict: string(model.VerdictRed), model.AttrRedCause: string(model.RedLint)})
		seedCauseEvent(t, s, model.EventQuestionAnswered, project, id,
			model.Attrs{model.AttrCause: string(model.QuestionStuck), model.AttrAnswer: resumeSlug})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, id, model.TaskGating, ""); err != nil {
				return err
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: id}); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, id, model.TaskDone, "")
		})
		clk.Advance(time.Hour)
	}
	end := clk.Now()
	mustUpdate(t, s)
	read := func(when string) model.CauseStats {
		t.Helper()
		got, err := s.StatsCauses(ctx, "", start.Add(-time.Second), end)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		return got
	}
	want := read("live")
	if want.Gated != 2 || len(want.Counts) != 2 || want.AnswersFrom.IsZero() || !want.Oldest.Equal(start) {
		t.Fatalf("live = %+v, want two gated tasks and two keys since %v", want, start)
	}
	check := func(when string) {
		t.Helper()
		if d := cmp.Diff(want, read(when)); d != "" {
			t.Errorf("%s (-live +got):\n%s", when, d)
		}
	}
	clk.Advance(archiveWindow + 24*time.Hour)
	b := archiveAt(clk.Now(), archiveDir(t))
	b.Limit = 1
	if got := mustArchive(t, s, b); got.Tasks != 1 {
		t.Fatalf("archived %+v, want one task", got)
	}
	check("SF-89 after the archive")
	clk.Advance(pruneWindow)
	if got := mustPrune(t, s, batchAt(clk.Now())); got.Tasks != 1 {
		t.Fatalf("pruned %+v, want one task", got)
	}
	check("SF-89 after the prune")
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	check("SF-89 after a rebuild")
}

// TestStatsCausesRelabelledSF89: see SCENARIOS SF-89. A task labelled learn after its events loses its costs.
func TestStatsCausesRelabelledSF89(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	seedCauseTask(t, s, causeTask, "p")
	seedCauseEvent(t, s, model.EventOwnerIntervened, "p", causeTask,
		model.Attrs{model.AttrKind: model.InterventionHoldLift})
	mustUpdate(t, s)
	if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET labels = '["learn"]' WHERE id = ?`, causeTask); err != nil {
		t.Fatal(err)
	}
	seedCauseEvent(t, s, model.EventTaskEdited, "p", causeTask, nil)
	mustUpdate(t, s)
	got, err := s.StatsCauses(ctx, "", clk.Now().Add(-time.Hour), clk.Now())
	if err != nil || len(got.Counts) != 0 {
		t.Errorf("StatsCauses = %+v, %v; want no cost", got, err)
	}
}
