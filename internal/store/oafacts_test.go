package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// oaFactsMigration is the migration that added the auto answer, arbiter ruling and late result facts.
const oaFactsMigration = "0096_decision_event_facts.sql"

func TestEventReadFacts(t *testing.T) {
	t.Run("OA-89_the_auto_answer_ruling_and_late_result_facts_follow_their_events", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		createFactRuns(t, s, holderA)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, ev := range restartFactEvents(holderA) {
				if _, err := tx.AppendEvent(ctx, ev); err != nil {
					return err
				}
			}
			return nil
		})
		f := decisionFacts(t, s, holderA)
		if f.AutoAnswers != 2 || f.ArbiterRulings != 1 {
			t.Fatalf("facts = %+v, want 2 auto answers and 1 ruling", f)
		}
		a := runFacts(t, s, factRunA)
		if a.LateSeq == 0 || a.LateDecidedSeq == 0 || a.LateDecidedSeq > a.LateSeq {
			t.Fatalf("facts of %s = %+v, want a late result newer than its decision", factRunA, a)
		}
		if b := runFacts(t, s, factRunB); b.LateSeq != 0 || b.LateDecidedSeq != 0 {
			t.Errorf("facts of %s = %+v, want no late result: a reconciled with another reason decides none", factRunB, b)
		}
		checkRestartFacts(t, s, holderA, func(f DecisionFacts) DecisionFacts { return f })
	})
	t.Run("OA-90_the_migration_backfills_them_from_the_events", func(t *testing.T) {
		ctx := context.Background()
		path := filepath.Join(t.TempDir(), "fanin.db")
		old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, oaFactsMigration))
		if err != nil {
			t.Fatalf("open before the migration: %v", err)
		}
		addPermissionColumns(t, old)
		leanEventsOn(t, old)
		createTasks(t, old, holderA, holderB)
		createFactRuns(t, old, holderA)
		leanEventsOff(t, old)
		dropPermissionColumns(t, old)
		for _, ev := range restartFactEvents(holderA) {
			attrs, err := ev.Attrs.Encode(ev.Type)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := old.db.ExecContext(ctx, `INSERT INTO events (type, project, task_id, run_id, at, detail,
				attrs) VALUES (?, ?, ?, ?, ?, ?, ?)`, string(ev.Type), ev.Project, string(ev.TaskID),
				string(ev.RunID), toDB(ev.At), ev.Detail, attrs); err != nil {
				t.Fatal(err)
			}
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
		if err != nil {
			t.Fatalf("open with the migration: %v", err)
		}
		closeOnCleanup(t, s)
		want := restartFactsFromEvents(t, s, holderA)
		got := decisionFacts(t, s, holderA)
		if got.AutoAnswers != want.AutoAnswers || got.ArbiterRulings != want.ArbiterRulings || want.AutoAnswers != 2 {
			t.Errorf("counts = %d and %d, want the events' %d and %d", got.AutoAnswers, got.ArbiterRulings,
				want.AutoAnswers, want.ArbiterRulings)
		}
		for _, run := range []model.RunID{factRunA, factRunB} {
			want, got := runFactsFromEvents(t, s, holderA, run), runFacts(t, s, run)
			if want.LateSeq == 0 && run == factRunA || got.LateSeq != want.LateSeq ||
				got.LateDecidedSeq != want.LateDecidedSeq {
				t.Errorf("late facts of %s = %d and %d, want the events' %d and %d", run, got.LateSeq,
					got.LateDecidedSeq, want.LateSeq, want.LateDecidedSeq)
			}
		}
		if f := decisionFacts(t, s, holderB); f.AutoAnswers != 0 || f.ArbiterRulings != 0 {
			t.Errorf("facts of a task without events = %+v, want zero counts", f)
		}
	})
}
