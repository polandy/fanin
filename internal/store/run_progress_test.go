package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// noteRun is the working run of the progress record tests.
const noteRun model.RunID = "np-1"

// The notes of the progress record tests.
const (
	noteLint = "verify: lint"
	notePass = "verify: pass"
	noteLast = "still fixing"
	stepTest = "test"
)

// createNoteRun adds task holderA with its working run noteRun.
func createNoteRun(t *testing.T, s *Store) model.Run {
	t.Helper()
	createTasks(t, s, holderA)
	run := model.Run{ID: noteRun, TaskID: holderA, Number: 1, Slot: 1, State: model.RunWorking}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateRun(ctx, run) })
	return run
}

// note writes one progress note of run through a quiet transaction.
func note(s *Store, run model.Run, detail string, attrs model.Attrs) error {
	return s.Quiet(context.Background(), func(ctx context.Context, tx *Tx) error {
		return tx.NoteProgress(ctx, run, project, detail, attrs)
	})
}

func runProgress(t *testing.T, s *Store, id model.RunID) RunProgress {
	t.Helper()
	got, ok, err := s.RunProgress(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("RunProgress(%s) = %t, %v; want a record", id, ok, err)
	}
	return got
}

// see SCENARIOS OB-15, EA-9
func TestRunProgress(t *testing.T) {
	ctx := context.Background()
	t.Run("OB-15_seven_notes_append_no_event_and_leave_one_record", func(t *testing.T) {
		s, clk := newStore(t)
		run := createNoteRun(t, s)
		seq, err := s.LastEventSeq(ctx)
		if err != nil {
			t.Fatal(err)
		}
		changed := s.Changed()
		notes := []struct {
			detail string
			attrs  model.Attrs
		}{
			{noteLint, model.Attrs{model.AttrVerifyStep: verifyLint}},
			{notePass, model.Attrs{model.AttrVerifyOutcome: string(model.VerifyOutcomePass)}},
			{noteLint, model.Attrs{model.AttrVerifyStep: verifyLint}},
			{"verify: test", model.Attrs{model.AttrVerifyStep: stepTest}},
			{"verify: fail", model.Attrs{model.AttrVerifyOutcome: string(model.VerifyOutcomeFail)}},
			{"fixing the test", nil},
			{noteLast, nil},
		}
		for _, n := range notes {
			clk.Advance(time.Second)
			if err := note(s, run, n.detail, n.attrs); err != nil {
				t.Fatalf("NoteProgress(%q): %v", n.detail, err)
			}
		}
		select {
		case <-changed:
			t.Error("a note signalled a store change, which wakes the scheduler and every stream client")
		default:
		}
		if got, err := s.LastEventSeq(ctx); err != nil || got != seq {
			t.Errorf("last event seq = %d, %v; want %d: a note appends no event", got, err, seq)
		}
		got := runProgress(t, s, noteRun)
		if len(got.Recent) != len(notes) {
			t.Fatalf("recent = %+v, want %d notes", got.Recent, len(notes))
		}
		want := RunProgress{RunID: noteRun, At: clk.Now(), Note: noteLast, FailedStep: stepTest,
			VerifyOutcome: model.VerifyOutcomeFail, Notes: len(notes), Recent: got.Recent}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("RunProgress (-want +got):\n%s", diff)
		}
		if last := got.Recent[len(got.Recent)-1]; last.Note != noteLast || !last.At.Equal(clk.Now()) {
			t.Errorf("newest recent note = %+v, want the last one at %v", last, clk.Now())
		}
		f := runFacts(t, s, noteRun)
		if f.Progress != noteLast || f.VerifyOutcome != model.VerifyOutcomeFail {
			t.Errorf("RunDecisionFacts = %+v, want the record's note and outcome", f)
		}
		tf := decisionFacts(t, s, holderA)
		if tf.FailedStep != stepTest || tf.FailedOutcome != model.VerifyOutcomeFail || tf.VerifyStep != "" {
			t.Errorf("task verify facts = %q %q %q, want the failed test", tf.VerifyStep, tf.FailedStep, tf.FailedOutcome)
		}
	})

	t.Run("OB-15_the_record_keeps_only_the_newest_notes", func(t *testing.T) {
		s, clk := newStore(t)
		run := createNoteRun(t, s)
		for i := range ProgressNotesKept + 3 {
			clk.Advance(time.Second)
			if err := note(s, run, fmt.Sprintf("note %d", i), nil); err != nil {
				t.Fatal(err)
			}
		}
		got := runProgress(t, s, noteRun)
		if len(got.Recent) != ProgressNotesKept || got.Recent[0].Note != "note 3" || got.Notes != ProgressNotesKept+3 {
			t.Errorf("record = %d notes, recent from %+v (%d kept); want the newest %d of %d", got.Notes,
				got.Recent[0], len(got.Recent), ProgressNotesKept, ProgressNotesKept+3)
		}
	})

	t.Run("EA-9_a_legacy_verify_note_folds_like_its_event", func(t *testing.T) {
		s, _ := newStore(t)
		run := createNoteRun(t, s)
		for _, d := range []string{noteLint, "verify: timeout"} {
			if err := note(s, run, d, nil); err != nil {
				t.Fatal(err)
			}
		}
		if got := runProgress(t, s, noteRun); got.FailedStep != verifyLint || got.VerifyOutcome != model.VerifyOutcomeTimeout {
			t.Errorf("record = %+v, want the timed-out lint step", got)
		}
	})

	t.Run("EA-11_a_malformed_note_is_refused_and_changes_nothing", func(t *testing.T) {
		s, _ := newStore(t)
		run := createNoteRun(t, s)
		for _, attrs := range []model.Attrs{
			{model.AttrVerifyStep: verifyLint, model.AttrVerifyOutcome: string(model.VerifyOutcomePass)},
			{model.AttrVerifyOutcome: badOutcome},
			{model.AttrHead: shaABC},
		} {
			if err := note(s, run, "verify: x", attrs); !errors.Is(err, model.ErrInvalidAttrs) {
				t.Errorf("NoteProgress(%v) = %v, want ErrInvalidAttrs", attrs, err)
			}
		}
		if _, ok, err := s.RunProgress(ctx, noteRun); err != nil || ok {
			t.Errorf("RunProgress = %t, %v; want no record", ok, err)
		}
	})

	t.Run("OB-15_an_unknown_run_has_no_record", func(t *testing.T) {
		s, _ := newStore(t)
		if _, ok, err := s.RunProgress(ctx, "nope"); err != nil || ok {
			t.Errorf("RunProgress = %t, %v; want none", ok, err)
		}
	})

	t.Run("OB-15_an_unreadable_record_is_corrupt", func(t *testing.T) {
		s, _ := newStore(t)
		run := createNoteRun(t, s)
		if err := note(s, run, "first", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE run_progress SET recent = 'nope'`); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.RunProgress(ctx, noteRun); !errors.Is(err, ErrCorrupt) {
			t.Errorf("RunProgress = %v, want ErrCorrupt", err)
		}
		if err := note(s, run, "second", nil); !errors.Is(err, ErrCorrupt) {
			t.Errorf("NoteProgress over a corrupt record = %v, want ErrCorrupt", err)
		}
	})

	t.Run("RP-32_an_events_only_run_keeps_its_event_facts", func(t *testing.T) {
		s, _ := newStore(t)
		createNoteRun(t, s)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: holderA,
				RunID: noteRun, Detail: notePass, Attrs: model.Attrs{
					model.AttrVerifyOutcome: string(model.VerifyOutcomePass)}})
			return err
		})
		if f := runFacts(t, s, noteRun); f.Progress != notePass || f.VerifyOutcome != model.VerifyOutcomePass {
			t.Errorf("RunDecisionFacts = %+v, want the event's note and outcome", f)
		}
	})
}
