package store

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	coalesceMigration = "0122"
	coalesceFile      = migrationDir + "/" + coalesceMigration + "_queue_wait_coalesce.sql"
	eventRowsSQL      = "SELECT concat_ws('|', seq, type_id, project_id, task_id, run_no, at, detail, attrs) FROM events ORDER BY seq"
	runIDSeqsSQL      = "SELECT seq FROM event_run_ids ORDER BY seq"
	versionSQL        = "SELECT max(version) FROM schema_migrations"
)

// waitStep appends one event to a task: queue_waiting with the kind and detail, or progress when kind is empty.
type waitStep struct {
	task   model.TaskID
	kind   model.WaitKind
	detail string
}

// waitStore is a store at the schema before the migration with the steps a minute apart, and the steps' seqs.
func waitStore(t *testing.T, steps []waitStep) (*Store, []string) {
	t.Helper()
	clk := clock.NewManual(t0)
	s, err := open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clk, migrationsBefore(t, coalesceMigration))
	if err != nil {
		t.Fatal(err)
	}
	createTasks(t, s, "t1", "t2")
	var seqs []string
	for _, st := range steps {
		clk.Advance(time.Minute)
		ev := model.Event{Type: model.EventProgress, Project: project, TaskID: st.task, Detail: st.detail}
		if st.kind != "" {
			ev.Type, ev.Attrs = model.EventQueueWaiting, map[string]string{model.AttrKind: string(st.kind)}
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			seq, err := tx.AppendEvent(ctx, ev)
			seqs = append(seqs, strconv.FormatInt(seq, 10))
			return err
		})
	}
	mustExec(t, s.db, "INSERT INTO event_run_ids (seq, run_id) SELECT seq, 'r' FROM events")
	return s, seqs
}

// reopen closes s and opens its file with the migrations.
func reopen(t *testing.T, s *Store, migrations fs.FS) (*Store, error) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := open(t.Context(), s.path, clock.NewManual(t0.Add(time.Hour)), migrations)
	if err == nil {
		closeOnCleanup(t, next)
	}
	return next, err
}

// TestQueueWaitCoalesceMigration covers SCENARIOS SQ-53.
func TestQueueWaitCoalesceMigration(t *testing.T) {
	const a, b = model.WaitSlotsBusy, model.WaitHold
	repeats := []waitStep{{"t1", a, ""}, {"t1", a, ""}, {"t1", a, ""}, {"t1", b, ""}, {"t1", b, ""}, {"t1", a, ""}, {"t1", a, ""}}
	for _, tc := range []struct {
		name  string
		steps []waitStep
		drop  []int // indexes of the steps whose rows go
	}{
		{"SQ-53_repeats_go", repeats, []int{1, 2, 4}},
		{"SQ-53_text_change_stays", []waitStep{{"t1", a, "x"}, {"t1", a, "y"}, {"t1", a, "y"}, {"t1", a, "x"}}, []int{2}},
		{"SQ-53_newest_stays", []waitStep{{"t1", a, ""}, {"t1", a, ""}}, nil},
		{"SQ-53_other_types_and_tasks_stay", []waitStep{{"t1", a, ""}, {"t2", a, ""}, {"t1", "", "p"}, {"t1", a, ""},
			{"t1", "", "p"}, {"t2", b, ""}, {"t1", a, ""}, {"t2", a, ""}}, []int{3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, seqs := waitStore(t, tc.steps)
			rows, ids := stringColumn(t, s.db, eventRowsSQL), stringColumn(t, s.db, runIDSeqsSQL)
			for _, i := range slices.Backward(tc.drop) {
				at := slices.Index(ids, seqs[i])
				rows, ids = slices.Delete(rows, at, at+1), slices.Delete(ids, at, at+1)
			}
			s, err := reopen(t, s, migrationFS)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(rows, stringColumn(t, s.db, eventRowsSQL)); d != "" {
				t.Errorf("event rows (-want +got):\n%s", d)
			}
			if d := cmp.Diff(ids, stringColumn(t, s.db, runIDSeqsSQL)); d != "" {
				t.Errorf("event_run_ids (-want +got):\n%s", d)
			}
		})
	}

	t.Run("SQ-53_facts_equal", func(t *testing.T) {
		s, _ := waitStore(t, repeats)
		// Today's code notes a state change in a column this old schema lacks.
		mustExec(t, s.db, "ALTER TABLE task_loop ADD COLUMN left_gating_seq INTEGER NOT NULL DEFAULT 0")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "t1", model.TaskRunning, "") })
		mustExec(t, s.db, "ALTER TABLE task_loop DROP COLUMN left_gating_seq")
		facts := func() model.TaskFacts {
			if _, err := s.RebuildStats(t.Context()); err != nil {
				t.Fatal(err)
			}
			f, ok, err := s.TaskFacts(t.Context(), "t1")
			if err != nil || !ok || len(f.QueuedByKind) != 2 {
				t.Fatalf("TaskFacts = %+v, %v, %v; want facts with two queued kinds", f, ok, err)
			}
			return f
		}
		before, rows := facts(), len(stringColumn(t, s.db, eventRowsSQL))
		var err error
		if s, err = reopen(t, s, migrationFS); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff(before, facts()); d != "" {
			t.Errorf("facts (-before +after):\n%s", d)
		}
		if got := len(stringColumn(t, s.db, eventRowsSQL)); got != rows-3 {
			t.Errorf("%d event rows after the migration, want %d", got, rows-3)
		}
	})

	t.Run("SQ-53_project_latest_valid", func(t *testing.T) {
		const nextSeq = "SELECT seq FROM sqlite_sequence WHERE name = 'events'"
		s, seqs := waitStore(t, repeats)
		next := stringColumn(t, s.db, nextSeq)
		s, err := reopen(t, s, migrationFS)
		if err != nil {
			t.Fatal(err)
		}
		latest := stringColumn(t, s.db, "SELECT e.seq FROM project_latest p LEFT JOIN events e ON e.seq = p.seq")
		if d := cmp.Diff(seqs[len(seqs)-1:], latest); d != "" {
			t.Errorf("events named by project_latest (-want +got):\n%s", d)
		}
		if d := cmp.Diff(next, stringColumn(t, s.db, nextSeq)); d != "" {
			t.Errorf("sqlite_sequence of events (-before +after):\n%s", d)
		}
	})

	t.Run("SQ-53_rolls_back", func(t *testing.T) {
		s, _ := waitStore(t, repeats)
		rows, version := stringColumn(t, s.db, eventRowsSQL), stringColumn(t, s.db, versionSQL)
		body, err := fs.ReadFile(migrationFS, coalesceFile)
		if err != nil {
			t.Fatal(err)
		}
		bad := migrationsBefore(t, coalesceMigration)
		bad[coalesceFile] = &fstest.MapFile{Data: append(body, "\nINSERT INTO nope VALUES (1);"...)}
		if _, err := reopen(t, s, bad); !errors.Is(err, ErrMigration) {
			t.Fatalf("open = %v, want ErrMigration", err)
		}
		db := rawDB(t, s.path)
		if d := cmp.Diff(rows, stringColumn(t, db, eventRowsSQL)); d != "" {
			t.Errorf("event rows after the failed migration (-before +after):\n%s", d)
		}
		if d := cmp.Diff(version, stringColumn(t, db, versionSQL)); d != "" {
			t.Errorf("schema version (-before +after):\n%s", d)
		}
	})
}
