package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	loopFactsMigration = "0069_task_loop_facts.sql"
	// unknownTask is a task ID no test creates.
	unknownTask model.TaskID = "no-such-task"
)

// factEvents is a task history that sets every fact more than once, in an order where only the newest counts.
func factEvents(id model.TaskID) []model.Event {
	ev := func(typ model.EventType, run model.RunID, detail string, at time.Duration) model.Event {
		return model.Event{Type: typ, Project: project, TaskID: id, RunID: run, Detail: detail, At: t0.Add(at)}
	}
	moved := ev(model.EventTaskState, "", string(model.TaskRunning), 4*time.Second)
	moved.From, moved.To = model.TaskQueued, model.TaskRunning
	review := func(at time.Duration) model.Event {
		e := ev(model.EventReviewResult, "r1", "#7 head abc", at)
		e.Attrs = model.Attrs{model.AttrVerdict: string(model.ReviewReady), model.AttrRound: "1", model.AttrHead: shaABC}
		return e
	}
	return []model.Event{
		ev(model.EventGateVerdict, "", "green #7: first", time.Second),
		ev(model.EventWorkerNudged, "r1", "pushed", 2*time.Second),
		review(3 * time.Second),
		ev(model.EventResultReported, "r1", "done_pr #7", 3*time.Second),
		moved,
		ev(model.EventResultReported, "r2", "done_pr #7", 5*time.Second),
		ev(model.EventWorkerNudged, "r2", "pushed", 6*time.Second),
		ev(model.EventWorkerNudged, "r2", "conflict", 7*time.Second),
		ev(model.EventGateVerdict, "", "green #7: second", 8*time.Second),
		review(9 * time.Second),
		ev(model.EventResultReported, "r2", "done_pr #7", 10*time.Second),
		ev(model.EventProgress, "r2", "after the facts", 11*time.Second),
	}
}

// factsFromEvents derives the facts of task id from its event log, the way the scheduler read them before task_loop
// kept them: the oracle the stored facts must match.
func factsFromEvents(t *testing.T, s *Store, id model.TaskID) DecisionFacts {
	t.Helper()
	evs, err := s.Events(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	f := DecisionFacts{TaskID: id}
	var moved int64
	reported := map[model.RunID]int64{}
	for _, e := range evs {
		switch e.Type {
		case model.EventGateVerdict:
			f.VerdictSeq, f.VerdictDetail, f.VerdictAt = e.Seq, e.Detail, e.At
		case model.EventReviewResult:
			f.ReviewRounds++
		case model.EventAutoAnswered:
			f.AutoAnswers++
		case model.EventArbiterRuled:
			f.ArbiterRulings++
		case model.EventWorkerNudged:
			if f.Nudges == nil {
				f.Nudges = map[string]int{}
			}
			f.Nudges[e.Detail]++
		case model.EventTaskState:
			moved = e.Seq
		case model.EventResultReported:
			reported[e.RunID] = e.Seq
		}
	}
	for _, e := range evs {
		if e.Type == model.EventResultReported && reported[e.RunID] == e.Seq && e.Seq > moved {
			f.Reported = append(f.Reported, e.RunID)
		}
	}
	return f
}

func decisionFacts(t *testing.T, s *Store, id model.TaskID) DecisionFacts {
	t.Helper()
	got, err := s.DecisionFacts(context.Background(), id)
	if err != nil {
		t.Fatalf("DecisionFacts(%s): %v", id, err)
	}
	return got
}

func TestDecisionFacts(t *testing.T) {
	ctx := context.Background()
	t.Run("RP-29_the_facts_follow_their_events_and_survive_a_drop_and_a_reopen", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		s := openStore(t, path, clock.NewManual(t0))
		createTasks(t, s, holderA, holderB)
		if diff := cmp.Diff(DecisionFacts{TaskID: holderB}, decisionFacts(t, s, holderB)); diff != "" {
			t.Errorf("DecisionFacts of a new task (-want +got):\n%s", diff)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, ev := range factEvents(holderA) {
				if _, err := tx.AppendEvent(ctx, ev); err != nil {
					return err
				}
			}
			return tx.SetLoopState(ctx, LoopState{TaskID: holderA, Merging: true})
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.DropLoopState(ctx, holderA) })
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = openStore(t, path, clock.NewManual(t0))
		want := factsFromEvents(t, s, holderA)
		if want.VerdictDetail != "green #7: second" || want.ReviewRounds != 2 || len(want.Reported) != 1 {
			t.Fatalf("the fixture lost its facts: %+v", want)
		}
		if diff := cmp.Diff(restartFactsFromEvents(t, s, holderA), decisionFacts(t, s, holderA)); diff != "" {
			t.Errorf("DecisionFacts after a drop and a reopen (-want +got):\n%s", diff)
		}
		if got := loopStates(t, s); len(got) != 0 {
			t.Errorf("LoopStates = %+v, want none: a facts-only row is no loop state", got)
		}
	})
	t.Run("RP-30_the_migration_backfills_the_facts_from_the_events", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, loopFactsMigration))
		if err != nil {
			t.Fatalf("open before the migration: %v", err)
		}
		insertPreRankTask(t, old, string(holderA), project, "", false, t0)
		insertPreRankTask(t, old, string(holderB), project, "", false, t0)
		for _, ev := range factEvents(holderA) {
			if _, err := old.db.ExecContext(ctx, `INSERT INTO events (type, project, task_id, run_id, at, detail,
				from_state, to_state) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, string(ev.Type), ev.Project, string(ev.TaskID),
				string(ev.RunID), toDB(ev.At), ev.Detail, string(ev.From), string(ev.To)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := old.db.ExecContext(ctx, `INSERT INTO task_loop (task_id, go_stands, updated_at) VALUES (?, 1, ?)`,
			string(holderB), toDB(t0)); err != nil {
			t.Fatal(err)
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
		if err != nil {
			t.Fatalf("open with the migration: %v", err)
		}
		closeOnCleanup(t, s)
		for _, id := range []model.TaskID{holderA, holderB} {
			if diff := cmp.Diff(restartFactsFromEvents(t, s, id), decisionFacts(t, s, id)); diff != "" {
				t.Errorf("DecisionFacts(%s) after the backfill (-want +got):\n%s", id, diff)
			}
		}
		want := []LoopState{{TaskID: holderB, GoStands: true, UpdatedAt: t0}}
		if diff := cmp.Diff(want, loopStates(t, s)); diff != "" {
			t.Errorf("LoopStates after the backfill (-want +got):\n%s", diff)
		}
	})
	t.Run("RP-31_failure_paths", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA, holderB)
		if got, err := s.DecisionFacts(ctx, unknownTask); err != nil || !cmp.Equal(got, DecisionFacts{TaskID: unknownTask}) {
			t.Errorf("DecisionFacts of an unknown task = %+v %v, want none, as its event log has none", got, err)
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM task_loop WHERE task_id = ?`, string(holderA)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DecisionFacts(ctx, holderA); !errors.Is(err, ErrNotFound) {
			t.Errorf("DecisionFacts without a task_loop row = %v, want ErrNotFound", err)
		}
		for _, col := range []string{"nudges", "reported_runs"} {
			if _, err := s.db.ExecContext(ctx, `UPDATE task_loop SET `+col+` = '{' WHERE task_id = ?`,
				string(holderB)); err != nil {
				t.Fatal(err)
			}
			if _, err := s.DecisionFacts(ctx, holderB); !errors.Is(err, ErrCorrupt) {
				t.Errorf("DecisionFacts with a broken %s = %v, want ErrCorrupt", col, err)
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE task_loop SET `+col+` = '' WHERE task_id = ?`,
				string(holderB)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE task_loop SET nudges = '{' WHERE task_id = ?`,
			string(holderB)); err != nil {
			t.Fatal(err)
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: project, TaskID: holderB,
				Detail: "pushed"})
			return err
		})
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("a nudge onto a broken nudges column = %v, want ErrCorrupt", err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE task_loop SET nudges = '', reported_runs = '[' WHERE task_id = ?`,
			string(holderB)); err != nil {
			t.Fatal(err)
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventResultReported, Project: project,
				TaskID: holderB, RunID: "r1", Detail: "done_pr #7"})
			return err
		})
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("a report onto a broken reported_runs column = %v, want ErrCorrupt", err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.DropLoopState(ctx, holderA); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: project,
				TaskID: holderA, Detail: "pushed"})
			return err
		})
		if _, err := s.DecisionFacts(ctx, holderA); !errors.Is(err, ErrNotFound) {
			t.Errorf("DecisionFacts after a drop and a nudge without a row = %v, want ErrNotFound: neither creates it", err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		for _, id := range []model.TaskID{holderB, unknownTask} {
			if _, err := s.DecisionFacts(ctx, id); err == nil || errors.Is(err, ErrNotFound) {
				t.Errorf("DecisionFacts(%s) on a closed store = %v, want a read error", id, err)
			}
		}
	})
}

// TestDecisionFactsVerdictAttrs: the newest gate_verdict keeps its attrs next to its summary detail (SCENARIOS EA-15).
func TestDecisionFactsVerdictAttrs(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
	createTasks(t, s, holderA)
	v := model.GateVerdict{Gate: "github", State: model.VerdictGreen, Ready: true, PR: 7, Head: shaABC,
		Summary: "all green"}
	detail, attrs, err := v.Record()
	if err != nil {
		t.Fatal(err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, TaskID: holderA,
			Detail: detail, Attrs: attrs, At: t0})
		return err
	})
	f := decisionFacts(t, s, holderA)
	got, err := model.GateVerdictParts(f.VerdictDetail, f.VerdictAttrs, f.VerdictAt)
	if err != nil || f.VerdictDetail != "all green" || got.PR != 7 || got.Head != shaABC || !got.Ready {
		t.Errorf("EA-15 verdict facts = %q %+v, %v; want the summary detail and PR 7 ready at %s", f.VerdictDetail, got, err,
			shaABC)
	}
}

// shaMoved is a PR head after shaABC.
const shaMoved = "def"

// see SCENARIOS MG-34
func TestCurrentPRHeads(t *testing.T) {
	heads := func(s *Store, id model.TaskID) (gated, verdict string, err error) {
		err = s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			cur, err := tx.CurrentPR(ctx, id)
			gated, verdict = cur.Gated, cur.Verdict
			return err
		})
		return gated, verdict, err
	}
	t.Run("MG-34_the_gated_head_and_the_newest_verdict_head", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		createTasks(t, s, holderA)
		v := model.GateVerdict{Gate: "github", State: model.VerdictGreen, PR: 7, Head: shaABC}
		detail, attrs, err := v.Record()
		if err != nil {
			t.Fatal(err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetLoopState(ctx, LoopState{TaskID: holderA, GatedHead: shaMoved}); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, TaskID: holderA,
				Detail: detail, Attrs: attrs, At: t0})
			return err
		})
		gated, verdict, err := heads(s, holderA)
		if err != nil || gated != shaMoved || verdict != shaABC {
			t.Errorf("CurrentPR = %q, %q, %v; want %s and %s", gated, verdict, err, shaMoved, shaABC)
		}
	})
	t.Run("MG-34_a_task_without_a_loop_row_is_not_found", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if _, _, err := heads(s, "nope"); !errors.Is(err, ErrNotFound) {
			t.Errorf("CurrentPR = %v, want ErrNotFound", err)
		}
	})
	t.Run("MG-34_broken_verdict_attrs_are_corrupt", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		createTasks(t, s, holderA)
		if _, err := s.db.ExecContext(context.Background(), `UPDATE task_loop SET verdict_attrs = '{' WHERE task_id = ?`,
			holderA); err != nil {
			t.Fatal(err)
		}
		if _, _, err := heads(s, holderA); !errors.Is(err, ErrCorrupt) {
			t.Errorf("CurrentPR = %v, want ErrCorrupt", err)
		}
	})
}

// see SCENARIOS CF-7
func TestLeftForConflict(t *testing.T) {
	left := func(s *Store, id model.TaskID) (out bool, err error) {
		err = s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			out, err = tx.LeftForConflict(ctx, id)
			return err
		})
		return out, err
	}
	for _, tc := range []struct {
		name string
		v    model.GateVerdict
		want bool
	}{
		{"CF-7_a_pending_verdict_for_a_conflict", model.GateVerdict{State: model.VerdictPending, BaseConflict: true}, true},
		{"CF-7_a_red_verdict_for_a_conflict", model.GateVerdict{State: model.VerdictRed, BaseConflict: true}, false},
		{"CF-7_a_pending_verdict", model.GateVerdict{State: model.VerdictPending}, false},
		{"CF-7_a_ready_verdict", model.GateVerdict{State: model.VerdictGreen, Ready: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
			createTasks(t, s, holderA)
			tc.v.PR = 7
			detail, attrs, err := tc.v.Record()
			if err != nil {
				t.Fatal(err)
			}
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, TaskID: holderA,
					Detail: detail, Attrs: attrs, At: t0})
				return err
			})
			if got, err := left(s, holderA); err != nil || got != tc.want {
				t.Errorf("LeftForConflict = %t, %v; want %t", got, err, tc.want)
			}
		})
	}
	t.Run("CF-7_an_unknown_task_is_not_found_and_broken_attrs_are_corrupt", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if _, err := left(s, "nope"); !errors.Is(err, ErrNotFound) {
			t.Errorf("LeftForConflict = %v, want ErrNotFound", err)
		}
		createTasks(t, s, holderA)
		if _, err := s.db.ExecContext(context.Background(), `UPDATE task_loop SET verdict_attrs = '{' WHERE task_id = ?`,
			holderA); err != nil {
			t.Fatal(err)
		}
		if _, err := left(s, holderA); !errors.Is(err, ErrCorrupt) {
			t.Errorf("LeftForConflict = %v, want ErrCorrupt", err)
		}
	})
}

// TestFactColumnsLiteralWithinLineLimit keeps the factColumns literal within the 120-column line limit.
func TestFactColumnsLiteralWithinLineLimit(t *testing.T) {
	const maxColumns = 120
	src, err := os.ReadFile("loopfacts.go")
	if err != nil {
		t.Fatalf("read loopfacts.go: %v", err)
	}
	inLiteral := false
	for i, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(line, "var factColumns = ") {
			inLiteral = true
		}
		if inLiteral && len(line) > maxColumns {
			t.Errorf("loopfacts.go:%d is %d columns, want at most %d: wrap the factColumns literal", i+1, len(line), maxColumns)
		}
		if inLiteral && strings.HasSuffix(line, "}") {
			break
		}
	}
	if !inLiteral {
		t.Fatal("var factColumns not found in loopfacts.go")
	}
}
