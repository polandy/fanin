package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// The task ids of the archive tests.
const (
	aOld    = "arch-old"
	aYoung  = "arch-young"
	aOpen   = "arch-open"
	aNext   = "arch-next"
	aCancel = "arch-cancel"
	aRun    = "arch-old-r1"
	// foreignRun is a run id that names no run of the archived task: its event keeps it in event_run_ids.
	foreignRun = "other-task-r9"
)

// archiveWindow is the archive window of the tests.
const archiveWindow = 14 * 24 * time.Hour

// archivedTask finishes id with a run, an answered question, a decision and a ledger row.
func archivedTask(t *testing.T, s *Store, id string) {
	t.Helper()
	createTasks(t, s, id)
	run := model.RunID(id + "-r1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, model.TaskID(id), model.TaskRunning, ""); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: model.TaskID(id), Number: 1}); err != nil {
			return err
		}
		q := question(model.TaskID(id))
		q.RunID = run
		qid, err := tx.AskQuestion(ctx, q)
		if err != nil {
			return err
		}
		if err := tx.AnswerQuestion(ctx, qid, nowLabel, model.AnsweredByOwner); err != nil {
			return err
		}
		if _, err := tx.AddDecision(ctx, model.Decision{TaskID: model.TaskID(id), RunID: run, Project: project,
			Question: "keep or move?", Options: []model.Option{{Label: "keep"}, {Label: "move"}}, Chosen: 1,
			Why: "the archive test needs one"}); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: model.TaskID(id)}); err != nil {
			return err
		}
		for _, r := range []model.RunID{run, foreignRun} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventLateResult, Project: project,
				TaskID: model.TaskID(id), RunID: r, Detail: "late"}); err != nil {
				return err
			}
		}
		if err := tx.SetTaskState(ctx, model.TaskID(id), model.TaskGating, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, model.TaskID(id), model.TaskDone, "")
	})
	if _, err := s.db.ExecContext(context.Background(), `INSERT INTO token_usage (project, task_id, run_id, shape,
		model, phase, label, input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens, missing, at, usd_eq,
		model_calls) VALUES (?, ?, ?, 'pr', 'm', 'implementation', 'x', 1, 2, 3, 4, 0, ?, NULL, 7)`,
		project, id, string(run), toDB(s.clock.Now())); err != nil {
		t.Fatal(err)
	}
}

// taskView is what the task readers answer for one task.
type taskView struct {
	Task      model.Task
	Runs      []model.Run
	Events    []model.Event
	Questions []model.OwnerQuestion
}

func viewOf(t *testing.T, r Reader, id model.TaskID) taskView {
	t.Helper()
	ctx := context.Background()
	var v taskView
	var err error
	if v.Task, err = r.Task(ctx, id); err != nil {
		t.Fatalf("Task(%s): %v", id, err)
	}
	if v.Runs, err = r.Runs(ctx, id); err != nil {
		t.Fatal(err)
	}
	if v.Events, err = r.Events(ctx, id); err != nil {
		t.Fatal(err)
	}
	if v.Questions, err = r.TaskQuestions(ctx, id); err != nil {
		t.Fatal(err)
	}
	return v
}

func archiveDir(t *testing.T) archive.Dir {
	t.Helper()
	return archive.Dir{Path: filepath.Join(t.TempDir(), archive.DirName)}
}

func archiveAt(now time.Time, dir archive.Dir) ArchiveBatch {
	return ArchiveBatch{Before: now.Add(-archiveWindow), Limit: ArchiveBatchTasks, Files: dir}
}

// dirOf is the archive directory of a test batch.
func dirOf(b ArchiveBatch) archive.Dir {
	return b.Files.(archive.Dir)
}

func mustArchive(t *testing.T, s *Store, b ArchiveBatch) Archived {
	t.Helper()
	got, err := s.ArchiveTasks(context.Background(), b)
	if err != nil {
		t.Fatalf("ArchiveTasks: %v", err)
	}
	return got
}

// oldTask is a store with aOld finished and past the window, with its stats derived.
func oldTask(t *testing.T) (*Store, ArchiveBatch) {
	t.Helper()
	s, clk := newStore(t)
	archivedTask(t, s, aOld)
	mustUpdate(t, s)
	clk.Advance(archiveWindow + 24*time.Hour)
	return s, archiveAt(clk.Now(), archiveDir(t))
}

func isLive(t *testing.T, s *Store, id model.TaskID) bool {
	t.Helper()
	_, err := s.Task(context.Background(), id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

// TestArchiveOB40: see SCENARIOS OB-40, OB-41. A finished task past the window moves to the archive file and reads
// the same from it; the ledger and the facts stay live.
func TestArchiveOB40(t *testing.T) {
	ctx := context.Background()
	t.Run("OB-40_a_task_past_the_window_is_archived_and_reads_the_same", func(t *testing.T) {
		s, b := oldTask(t)
		before := viewOf(t, s, aOld)
		if len(before.Runs) != 1 || len(before.Questions) != 1 || !slices.ContainsFunc(before.Events,
			func(e model.Event) bool { return e.RunID == foreignRun }) {
			t.Fatalf("seed = %+v; want a run, a question and an event of another task's run", before)
		}
		got := mustArchive(t, s, b)
		if want := (Archived{Tasks: 1, Files: 1}); got != want {
			t.Errorf("ArchiveTasks = %+v, want %+v", got, want)
		}
		if isLive(t, s, aOld) {
			t.Fatal("the archived task is still live")
		}
		ts, err := s.Tombstone(ctx, aOld)
		if err != nil || ts.State != model.TaskDone || ts.Project != project {
			t.Fatalf("Tombstone = %+v, %v; want a done tombstone", ts, err)
		}
		v, err := s.ArchivedTask(ctx, aOld, dirOf(b))
		if err != nil {
			t.Fatalf("ArchivedTask: %v", err)
		}
		t.Cleanup(func() {
			if err := v.Close(); err != nil {
				t.Error(err)
			}
		})
		if diff := cmp.Diff(before, viewOf(t, v.Reader(), aOld)); diff != "" {
			t.Errorf("archived task reads differently (-before +after):\n%s", diff)
		}
		var ledger, facts, runs, events, runIDs int
		for q, n := range map[string]*int{
			`SELECT COUNT(*) FROM token_usage WHERE task_id = ?`: &ledger,
			`SELECT COUNT(*) FROM task_facts WHERE task_id = ?`:  &facts,
			`SELECT COUNT(*) FROM runs WHERE task_id = ?`:        &runs,
			`SELECT COUNT(*) FROM events WHERE task_id = ?`:      &events,
		} {
			if err := s.db.QueryRowContext(ctx, q, aOld).Scan(n); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM event_run_ids
			WHERE seq NOT IN (SELECT seq FROM events)`).Scan(&runIDs); err != nil {
			t.Fatal(err)
		}
		if ledger != 1 || facts != 1 || runs != 0 || events != 0 || runIDs != 0 {
			t.Errorf("live rows: ledger %d, facts %d, runs %d, events %d, orphan run ids %d; want 1, 1, 0, 0, 0",
				ledger, facts, runs, events, runIDs)
		}
		if _, err := s.RebuildStats(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_facts WHERE task_id = ? AND finished_at > 0`,
			aOld).Scan(&facts); err != nil || facts != 1 {
			t.Errorf("facts after a rebuild = %d, %v; want the archived task's facts kept", facts, err)
		}
	})
	t.Run("OB-40_a_task_inside_the_window_or_not_terminal_stays", func(t *testing.T) {
		s, clk := newStore(t)
		archivedTask(t, s, aYoung)
		createTasks(t, s, aOpen)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, aOpen, model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, aOpen, model.TaskFailed, "")
		})
		mustUpdate(t, s)
		clk.Advance(archiveWindow - time.Hour)
		if got := mustArchive(t, s, archiveAt(clk.Now(), archiveDir(t))); got.Tasks != 0 {
			t.Errorf("ArchiveTasks = %+v; want the young task kept", got)
		}
		clk.Advance(10 * archiveWindow)
		got := mustArchive(t, s, archiveAt(clk.Now(), archiveDir(t)))
		if got.Tasks != 1 || !isLive(t, s, aOpen) || isLive(t, s, aYoung) {
			t.Errorf("ArchiveTasks = %+v, failed task live %t; want only the done task archived", got, isLive(t, s, aOpen))
		}
	})
	t.Run("OB-40_a_task_with_events_above_the_watermark_stays", func(t *testing.T) {
		s, clk := newStore(t)
		archivedTask(t, s, aOld)
		clk.Advance(2 * archiveWindow)
		if got := mustArchive(t, s, archiveAt(clk.Now(), archiveDir(t))); got.Tasks != 0 || !isLive(t, s, aOld) {
			t.Errorf("ArchiveTasks = %+v; want the task kept until its facts are derived", got)
		}
	})
	t.Run("OB-40_batches_stop_at_the_limit", func(t *testing.T) {
		s, clk := newStore(t)
		archivedTask(t, s, aOld)
		archivedTask(t, s, aYoung)
		mustUpdate(t, s)
		clk.Advance(2 * archiveWindow)
		b := archiveAt(clk.Now(), archiveDir(t))
		b.Limit = 1
		first := mustArchive(t, s, b)
		second := mustArchive(t, s, b)
		third := mustArchive(t, s, b)
		if !first.Full(b) || first.Tasks != 1 || second.Tasks != 1 || third.Tasks != 0 || third.Full(b) {
			t.Errorf("batches = %+v, %+v, %+v; want one task each, then none", first, second, third)
		}
		lines, err := dirOf(b).Read(mustFile(t, s, aOld))
		if err != nil || len(lines) != 2 {
			t.Errorf("archive file = %d lines, %v; want both tasks in one month file", len(lines), err)
		}
	})
	t.Run("OB-40_an_invalid_batch_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.ArchiveTasks(ctx, ArchiveBatch{}); !errors.Is(err, ErrInvalid) {
			t.Errorf("ArchiveTasks(empty) = %v, want ErrInvalid", err)
		}
	})
}

func mustFile(t *testing.T, s *Store, id model.TaskID) string {
	t.Helper()
	ts, err := s.Tombstone(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return ts.File
}

// TestArchiveIDsOB43: see SCENARIOS OB-43. Ids, waits and superseded_by chains resolve across the boundary.
func TestArchiveIDsOB43(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	archivedTask(t, s, aOld)
	createTasks(t, s, aCancel)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskState(ctx, aCancel, model.TaskCanceled, "")
	})
	if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET superseded_by = ? WHERE id = ?`, aOld, aCancel); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s)
	clk.Advance(2 * archiveWindow)
	if got := mustArchive(t, s, archiveAt(clk.Now(), archiveDir(t))); got.Tasks != 2 {
		t.Fatalf("ArchiveTasks = %+v; want both archived", got)
	}
	nt := task(aNext)
	nt.After = []model.TaskID{aCancel}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, nt) })
	ready, err := s.Ready(ctx, project)
	if err != nil || len(ready) != 1 || ready[0].ID != aNext {
		t.Errorf("Ready = %v, %v; want the task waiting on an archived chain ending done", ready, err)
	}
	if end, err := s.ResolveAfter(ctx, aCancel); err != nil || end != aOld {
		t.Errorf("ResolveAfter(%s) = %s, %v; want %s", aCancel, end, err, aOld)
	}
	if ref, err := s.TaskRef(ctx, aOld); err != nil || ref.State != model.TaskDone || ref.Title != "title "+aOld {
		t.Errorf("TaskRef = %+v, %v; want the tombstone", ref, err)
	}
	done, err := s.DoneIDsOf(ctx, []model.TaskID{aOld, aCancel})
	if err != nil || !done[aOld] || done[aCancel] {
		t.Errorf("DoneIDsOf = %v, %v; want the archived done task only", done, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task(aOld)); !errors.Is(err, ErrInvalid) {
			t.Errorf("CreateTask(archived id) = %v, want ErrInvalid", err)
		}
		return nil
	})
	t.Run("OB-43_an_archived_id_is_never_handed_out_again", func(t *testing.T) {
		s, clk := newStore(t)
		archivedTask(t, s, project+"-1")
		mustUpdate(t, s)
		clk.Advance(2 * archiveWindow)
		if got := mustArchive(t, s, archiveAt(clk.Now(), archiveDir(t))); got.Tasks != 1 {
			t.Fatalf("ArchiveTasks = %+v; want it archived", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			id, err := tx.NextTaskID(ctx, project)
			if err != nil || id != model.TaskID(project+"-2") {
				t.Errorf("NextTaskID = %s, %v; want %s-2", id, err, project)
			}
			return err
		})
	})
	if _, err := s.TaskRef(ctx, "arch-none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("TaskRef(unknown) = %v, want ErrNotFound", err)
	}
}

// TestArchiveFailuresOB42: see SCENARIOS OB-42. Write, verify, then delete: a write or verify failure deletes
// nothing, a crash before the delete archives again to the same bytes, and rows that change after the copy stay.
func TestArchiveFailuresOB42(t *testing.T) {
	ctx := context.Background()
	t.Run("OB-42_a_write_failure_deletes_nothing", func(t *testing.T) {
		s, b := oldTask(t)
		if err := os.WriteFile(dirOf(b).Path, []byte("a file, not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ArchiveTasks(ctx, b); err == nil {
			t.Fatal("ArchiveTasks into an unwritable directory = nil, want an error")
		}
		if !isLive(t, s, aOld) {
			t.Error("the task left the live store though its archive write failed")
		}
	})
	t.Run("OB-42_a_verify_failure_deletes_nothing", func(t *testing.T) {
		s, b := oldTask(t)
		d := dirOf(b)
		d.AfterWrite = func(path string) error { return os.WriteFile(path, []byte("torn"), 0o600) }
		b.Files = d
		if _, err := s.ArchiveTasks(ctx, b); !errors.Is(err, archive.ErrVerify) {
			t.Fatalf("ArchiveTasks = %v, want archive.ErrVerify", err)
		}
		if !isLive(t, s, aOld) {
			t.Error("the task left the live store though its archive read back wrong")
		}
		if _, err := s.Tombstone(ctx, aOld); !errors.Is(err, ErrNotFound) {
			t.Errorf("Tombstone = %v, want none", err)
		}
	})
	t.Run("OB-42_a_crash_before_the_delete_archives_again_to_the_same_bytes", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		seedFresh(t, path)
		crash := errors.New("crash before the delete")
		hooked, err := Open(ctx, path, clock.NewManual(t0), WithWriteHook(func(_ int, op string) error {
			if op == "ArchiveTasks" {
				return crash
			}
			return nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		archivedTask(t, hooked, aOld)
		mustUpdate(t, hooked)
		b := archiveAt(t0.Add(2*archiveWindow), archiveDir(t))
		if _, err := hooked.ArchiveTasks(ctx, b); !errors.Is(err, crash) {
			t.Fatalf("ArchiveTasks = %v, want the crash", err)
		}
		if err := hooked.Close(); err != nil {
			t.Fatal(err)
		}
		name, err := archive.FileName(project, t0)
		if err != nil {
			t.Fatal(err)
		}
		first, err := os.ReadFile(filepath.Join(dirOf(b).Path, name))
		if err != nil {
			t.Fatalf("archive file after the crash: %v", err)
		}
		s := openStore(t, path, clock.NewManual(t0))
		if !isLive(t, s, aOld) {
			t.Fatal("the crash deleted the task")
		}
		if got := mustArchive(t, s, b); got.Tasks != 1 {
			t.Fatalf("ArchiveTasks after the crash = %+v, want the task archived", got)
		}
		second, err := os.ReadFile(filepath.Join(dirOf(b).Path, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(first) != string(second) {
			t.Error("the second write changed the archive file; want the same bytes")
		}
		lines, err := dirOf(b).Read(name)
		if err != nil || len(lines) != 1 {
			t.Errorf("archive file = %d lines, %v; want one", len(lines), err)
		}
	})
	t.Run("OB-42_a_task_that_changes_after_the_copy_stays_live", func(t *testing.T) {
		s, b := oldTask(t)
		d := dirOf(b)
		d.AfterWrite = func(string) error {
			_, err := s.db.ExecContext(ctx, `UPDATE tasks SET title = 'renamed' WHERE id = ?`, aOld)
			return err
		}
		b.Files = d
		got := mustArchive(t, s, b)
		if want := (Archived{Files: 1, Changed: 1}); got != want || !isLive(t, s, aOld) {
			t.Errorf("ArchiveTasks = %+v, want %+v with the task live", got, want)
		}
	})
}

// TestArchiveReadOB41: see SCENARIOS OB-41. A tombstone whose archive is damaged is an error, never "no history".
func TestArchiveReadOB41(t *testing.T) {
	ctx := context.Background()
	for name, damage := range map[string]func(path string) error{
		"corrupt_file": func(path string) error { return os.WriteFile(path, []byte("not gzip"), 0o600) },
		"missing_file": os.Remove,
	} {
		t.Run("OB-41_"+name+"_is_an_error", func(t *testing.T) {
			s, b := oldTask(t)
			mustArchive(t, s, b)
			if err := damage(filepath.Join(dirOf(b).Path, mustFile(t, s, aOld))); err != nil {
				t.Fatal(err)
			}
			_, err := s.ArchivedTask(ctx, aOld, dirOf(b))
			if err == nil || errors.Is(err, ErrNotFound) {
				t.Errorf("ArchivedTask = %v; want an archive error, not ErrNotFound", err)
			}
		})
	}
	t.Run("OB-41_a_file_without_the_line_is_ErrMissing", func(t *testing.T) {
		s, b := oldTask(t)
		mustArchive(t, s, b)
		if _, err := s.db.ExecContext(ctx, `UPDATE task_tombstones SET archive_file = ? WHERE id = ?`,
			project+"-1999-01"+archive.FileSuffix, aOld); err != nil {
			t.Fatal(err)
		}
		if err := dirOf(b).Merge(project+"-1999-01"+archive.FileSuffix, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ArchivedTask(ctx, aOld, dirOf(b)); !errors.Is(err, archive.ErrMissing) {
			t.Errorf("ArchivedTask = %v, want archive.ErrMissing", err)
		}
	})
	t.Run("OB-41_a_task_never_archived_is_not_found", func(t *testing.T) {
		s, b := oldTask(t)
		if _, err := s.ArchivedTask(ctx, aOld, dirOf(b)); !errors.Is(err, ErrNotFound) {
			t.Errorf("ArchivedTask(live) = %v, want ErrNotFound", err)
		}
	})
}

// TestArchiveLineSchemaOB41: see SCENARIOS OB-41, OB-44. A line naming a table or column this schema lacks is
// corrupt, and the tombstones are listed and counted.
func TestArchiveLineSchemaOB41(t *testing.T) {
	ctx := context.Background()
	for name, edit := range map[string]func(l *archive.Line){
		"unknown_table":  func(l *archive.Line) { l.Tables["nope"] = []archive.Row{{"x": int64(1)}} },
		"unknown_column": func(l *archive.Line) { l.Tables[tableTasks][0]["nope"] = int64(1) },
		"bad_row":        func(l *archive.Line) { l.Tables[tableRuns] = []archive.Row{{"id": "r9"}} },
		"event_type_id":  func(l *archive.Line) { l.Tables[tableEvents][0][eventColType] = int64(1) },
		"event_column":   func(l *archive.Line) { l.Tables[tableEvents][0]["nope"] = int64(1) },
	} {
		t.Run("OB-41_"+name+"_is_an_error", func(t *testing.T) {
			s, b := oldTask(t)
			mustArchive(t, s, b)
			file := mustFile(t, s, aOld)
			l, err := dirOf(b).Find(file, aOld)
			if err != nil {
				t.Fatal(err)
			}
			edit(&l)
			if err := dirOf(b).Merge(file, []archive.Line{l}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ArchivedTask(ctx, aOld, dirOf(b)); err == nil || errors.Is(err, ErrNotFound) {
				t.Errorf("ArchivedTask = %v; want an error, not ErrNotFound", err)
			}
		})
	}
	t.Run("OB-44_tombstones_are_listed_and_counted", func(t *testing.T) {
		s, b := oldTask(t)
		mustArchive(t, s, b)
		ts, err := s.Tombstones(ctx)
		if err != nil || len(ts) != 1 || ts[0].ID != aOld || ts[0].Task().State != model.TaskDone {
			t.Errorf("Tombstones = %+v, %v; want the one archived task", ts, err)
		}
		if n, err := s.TombstoneCount(ctx); err != nil || n != 1 {
			t.Errorf("TombstoneCount = %d, %v; want 1", n, err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			ref, err := tx.TaskRef(ctx, aOld)
			if err != nil || ref.ID != aOld {
				t.Errorf("Tx.TaskRef = %+v, %v; want the tombstone", ref, err)
			}
			return nil
		})
		if _, err := s.db.ExecContext(ctx, `UPDATE task_tombstones SET state = 'bogus'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Tombstone(ctx, aOld); !errors.Is(err, ErrCorrupt) {
			t.Errorf("Tombstone with a bad state = %v, want ErrCorrupt", err)
		}
	})
}
