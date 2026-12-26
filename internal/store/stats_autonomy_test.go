package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// autonomyStore is a store whose stop class is the question's cause, with task t1.
func autonomyStore(t *testing.T) (*Store, *clock.Manual) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fanin.db")
	seedFresh(t, path)
	clk := clock.NewManual(t0)
	s, err := Open(context.Background(), path, clk, WithStopClass(
		func(q model.OwnerQuestion, _ model.Task) model.StopClass { return model.StopClass(q.Cause) }))
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	closeOnCleanup(t, s)
	createTasks(t, s, "t1")
	return s, clk
}

func autonomyRows(t *testing.T, s *Store, clk *clock.Manual) []model.AutonomyRow {
	t.Helper()
	d, err := s.StatsData(context.Background(), t0.Add(-time.Hour), clk.Now())
	if err != nil {
		t.Fatalf("StatsData: %v", err)
	}
	return d.Autonomy
}

// TestAutonomyStatsAU40: see SCENARIOS AU-40. The three measures are read from the events with their typed attrs;
// an update and a rebuild give the same rows, and a failed read is an error, never a zero.
func TestAutonomyStatsAU40(t *testing.T) {
	ctx := context.Background()
	t.Run("AU-40_update_equals_rebuild", func(t *testing.T) {
		s, clk := autonomyStore(t)
		clk.Advance(time1m)
		var id string
		mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
			q := question("t1")
			q.Cause = model.StopSecret
			id, err = tx.AskQuestion(ctx, q)
			return err
		})
		clk.Advance(10 * time1m)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.AnswerQuestion(ctx, id, nowLabel, model.AnsweredByOwner); err != nil {
				return err
			}
			for _, ev := range []model.Event{
				{Type: model.EventAutoAnswered, Attrs: model.Attrs{model.AttrClass: string(model.StopClassWorker)}},
				{Type: model.EventAutoRefused, Attrs: model.Attrs{model.AttrClass: string(model.StopClassWorker),
					model.AttrLimit: string(model.LimitClass)}},
			} {
				ev.Project, ev.TaskID = project, "t1"
				if _, err := tx.AppendEvent(ctx, ev); err != nil {
					return err
				}
			}
			return nil
		})
		row := func(m model.Measure, class model.StopClass, limit string, secs float64) model.AutonomyRow {
			return model.AutonomyRow{TaskID: "t1", Project: project, Measure: m, Class: string(class), Limit: limit,
				Seconds: secs, At: clk.Now()}
		}
		want := []model.AutonomyRow{
			row(model.MeasureAutoAnswers, model.StopClassWorker, "", 0),
			row(model.MeasureAutoRefusals, model.StopClassWorker, string(model.LimitClass), 0),
			row(model.MeasureOwnerWait, model.StopClassSecret, "", 600),
		}
		clk.Advance(time1m)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		updated := autonomyRows(t, s, clk)
		if d := cmp.Diff(want, updated); d != "" {
			t.Fatalf("rows after update (-want +got):\n%s", d)
		}
		if _, err := s.RebuildStats(ctx); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff(updated, autonomyRows(t, s, clk)); d != "" {
			t.Errorf("rebuild differs from update (-update +rebuild):\n%s", d)
		}
	})
	t.Run("AU-40_a_wait_is_the_answered_question_s", func(t *testing.T) {
		s, clk := autonomyStore(t)
		ask := func(kind model.QuestionKind, cause model.StopClass) (id string) {
			mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
				q := question("t1")
				q.Kind, q.Cause = kind, model.StopCause(cause)
				id, err = tx.AskQuestion(ctx, q)
				return err
			})
			return id
		}
		ask(model.QuestionStuck, model.StopClassSecret)
		clk.Advance(100 * time1m)
		second := ask(model.QuestionBlocker, model.StopClassWorker)
		clk.Advance(10 * time1m)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.AnswerQuestion(ctx, second, nowLabel, model.AnsweredByOwner)
		})
		want := []model.AutonomyRow{{TaskID: "t1", Project: project, Measure: model.MeasureOwnerWait,
			Class: string(model.StopClassWorker), Seconds: 600, At: clk.Now()}}
		clk.Advance(time1m)
		if d := cmp.Diff(want, autonomyRows(t, s, clk)); d != "" {
			t.Errorf("rows (-want +got):\n%s", d)
		}
	})
	t.Run("AU-40_events_without_attrs_count_under_other", func(t *testing.T) {
		s, clk := autonomyStore(t)
		at := toDB(t0.Add(time1m))
		rawEvent(t, s, model.EventAutoRefused, project, "t1", at, "", "", "")
		rawEvent(t, s, model.EventQuestionAsked, project, "t1", at, "", "", `{"kind":"real"}`)
		rawEvent(t, s, model.EventQuestionAnswered, project, "t1", at, "", "", `{"kind":"real"}`)
		clk.Advance(2 * time1m)
		got := autonomyRows(t, s, clk)
		other := string(model.StopClassOther)
		if len(got) != 2 || got[0].Class != other || got[0].Limit != other || got[1].Class != other ||
			got[1].Measure != model.MeasureOwnerWait {
			t.Errorf("rows = %+v; want a refusal and a wait under other", got)
		}
	})
	t.Run("AU-40_an_unreadable_event_read_is_an_error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		seedFresh(t, path)
		broken := errors.New("disk gone")
		s, err := Open(ctx, path, clock.NewManual(t0), WithReadHook(func(query string) error {
			if strings.Contains(query, "'$.limit'") {
				return broken
			}
			return nil
		}))
		if err != nil {
			t.Fatalf("Open(%s): %v", path, err)
		}
		closeOnCleanup(t, s)
		if _, err := s.StatsData(ctx, t0, t0.Add(time1m)); !errors.Is(err, broken) {
			t.Errorf("StatsData = %v, want the read error", err)
		}
	})
}
