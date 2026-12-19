package store

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

const exploreMigration = "0087_explore.sql"

func startExploreRun(t *testing.T, s *Store, p string) int64 {
	t.Helper()
	var id int64
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		id, err = tx.StartExploreRun(ctx, ExploreRun{Project: p, Seed: "s1", ToolVersion: "0.4.0", ArtifactDir: "/runs/x"})
		return err
	})
	return id
}

func finishExploreRun(t *testing.T, s *Store, id int64, status, reason string) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.FinishExploreRun(ctx, id, status, reason)
	})
}

func upsertFinding(t *testing.T, s *Store, runID int64, fp string) (ExploreFinding, bool) {
	t.Helper()
	var (
		got     ExploreFinding
		created bool
	)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		got, created, err = tx.UpsertExploreFinding(ctx, ExploreFinding{Project: project, RunID: runID, Property: "no-errors",
			Fingerprint: fp, TracePath: "/runs/x/trace", Screenshots: []string{"/runs/x/1.png"}, ReproCmd: "bombadil --reproduce"})
		return err
	})
	return got, created
}

// TestExploreRunLifecycleEX24 covers the run row: start, finish and the newest run per project.
func TestExploreRunLifecycleEX24(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	if _, err := s.LastExploreRun(ctx, project); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LastExploreRun without a run = %v, want ErrNotFound", err)
	}
	id := startExploreRun(t, s, project)
	got, err := s.LastExploreRun(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	want := ExploreRun{ID: id, Project: project, Started: t0, Status: ExploreRunRunning, Seed: "s1", ToolVersion: "0.4.0",
		ArtifactDir: "/runs/x"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("running run (-want +got):\n%s", diff)
	}
	clk.Advance(90 * time.Second)
	finishExploreRun(t, s, id, ExploreRunFinished, "time_limit")
	got, _ = s.LastExploreRun(ctx, project)
	want.Status, want.ExitReason, want.Finished, want.Duration = ExploreRunFinished, "time_limit", t0.Add(90*time.Second), 90*time.Second
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("finished run (-want +got):\n%s", diff)
	}
	other := startExploreRun(t, s, projectB)
	if last, _ := s.LastExploreRun(ctx, project); last.ID != id {
		t.Fatalf("LastExploreRun(%s) = run %d, want %d; another project's run %d must not count", project, last.ID, id, other)
	}
}

// TestExploreFailedRunEX15 covers a run that errored: it keeps its reason and no finding, and a second finish is refused.
func TestExploreFailedRunEX15(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	id := startExploreRun(t, s, project)
	finishExploreRun(t, s, id, ExploreRunErrored, "exit 1")
	got, _ := s.LastExploreRun(ctx, project)
	if got.Status != ExploreRunErrored || got.ExitReason != "exit 1" {
		t.Fatalf("run = %+v, want errored with reason %q", got, "exit 1")
	}
	if fs, err := s.ListFindings(ctx, project); err != nil || len(fs) != 0 {
		t.Fatalf("ListFindings after an errored run = %v, %v; want none", fs, err)
	}
	for name, fn := range map[string]func(*Tx) error{
		"finish twice":   func(tx *Tx) error { return tx.FinishExploreRun(ctx, id, ExploreRunFinished, "") },
		"unknown run":    func(tx *Tx) error { return tx.FinishExploreRun(ctx, 999, ExploreRunFinished, "") },
		"running status": func(tx *Tx) error { return tx.FinishExploreRun(ctx, id, ExploreRunRunning, "") },
		"bad status":     func(tx *Tx) error { return tx.FinishExploreRun(ctx, id, "nap", "") },
	} {
		t.Run(name, func(t *testing.T) {
			if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return fn(tx) }); err == nil {
				t.Fatal("want an error")
			}
		})
	}
	if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		_, err := tx.StartExploreRun(ctx, ExploreRun{})
		return err
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("StartExploreRun without a project = %v, want ErrInvalid", err)
	}
}

// TestExploreDuplicateFingerprintEX11 covers one finding seen by two runs: one row, first_seen kept, last_seen moved.
func TestExploreDuplicateFingerprintEX11(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	r1 := startExploreRun(t, s, project)
	first, created := upsertFinding(t, s, r1, "fp1")
	if !created || first.Status != FindingNew || first.SeenCount != 1 || !first.FirstSeen.Equal(t0) {
		t.Fatalf("first sight = %+v created=%v, want a new row seen once at t0", first, created)
	}
	finishExploreRun(t, s, r1, ExploreRunFinished, "")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetFindingStatus(ctx, project, "fp1", FindingIgnored)
	})
	clk.Advance(24 * time.Hour)
	r2 := startExploreRun(t, s, project)
	again, created := upsertFinding(t, s, r2, "fp1")
	if created {
		t.Fatal("the second sight created a row")
	}
	if again.ID != first.ID || again.RunID != r1 || again.LastRunID != r2 || again.SeenCount != 2 ||
		!again.FirstSeen.Equal(t0) || !again.LastSeen.Equal(t0.Add(24*time.Hour)) || again.Status != FindingIgnored {
		t.Fatalf("second sight = %+v, want the same row, first_seen kept, seen twice, still ignored", again)
	}
	upsertFinding(t, s, r2, "fp2")
	all, err := s.ListFindings(ctx, project)
	if err != nil || len(all) != 2 || all[0].Fingerprint != "fp1" {
		t.Fatalf("ListFindings = %v, %v; want fp1 (last seen newest) then fp2", all, err)
	}
	if got, _ := s.ListFindings(ctx, projectB); len(got) != 0 {
		t.Fatalf("ListFindings(%s) = %v, want none", projectB, got)
	}
	if diff := cmp.Diff([]string{"/runs/x/1.png"}, all[0].Screenshots); diff != "" {
		t.Fatalf("screenshots (-want +got):\n%s", diff)
	}
}

// TestExploreFindingTaskAndStatusEX13 covers the finding's task, its status and the refusals.
func TestExploreFindingTaskAndStatusEX13(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	r1 := startExploreRun(t, s, project)
	upsertFinding(t, s, r1, "fp1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetFindingStatus(ctx, project, "fp1", FindingConfirmed); err != nil {
			return err
		}
		return tx.SetFindingTask(ctx, project, "fp1", "proj-a-explore-fp1")
	})
	got, _ := s.ListFindings(ctx, project)
	if got[0].Status != FindingConfirmed || got[0].TaskID != "proj-a-explore-fp1" {
		t.Fatalf("finding = %+v, want confirmed with its task", got[0])
	}
	if _, created := upsertFinding(t, s, r1, "fp1"); created {
		t.Fatal("a repeat created a row")
	}
	if got, _ = s.ListFindings(ctx, project); got[0].TaskID != "proj-a-explore-fp1" || got[0].Status != FindingConfirmed {
		t.Fatalf("a repeat changed %+v; the task and status must stay", got[0])
	}
	for name, tc := range map[string]struct {
		fn   func(ctx context.Context, tx *Tx) error
		want error
	}{
		"unknown status": {func(ctx context.Context, tx *Tx) error { return tx.SetFindingStatus(ctx, project, "fp1", "nap") }, ErrInvalid},
		"status unknown finding": {func(ctx context.Context, tx *Tx) error {
			return tx.SetFindingStatus(ctx, project, "nope", FindingIgnored)
		}, ErrNotFound},
		"task unknown finding": {func(ctx context.Context, tx *Tx) error { return tx.SetFindingTask(ctx, project, "nope", "t") }, ErrNotFound},
		"upsert unknown run": {func(ctx context.Context, tx *Tx) error {
			_, _, err := tx.UpsertExploreFinding(ctx, ExploreFinding{Project: project, RunID: 999, Property: "p", Fingerprint: "fp9"})
			return err
		}, nil},
		"upsert without fingerprint": {func(ctx context.Context, tx *Tx) error {
			_, _, err := tx.UpsertExploreFinding(ctx, ExploreFinding{Project: project, RunID: r1, Property: "p"})
			return err
		}, ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			err := s.Transition(ctx, tc.fn)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestExploreMigrationOnExistingDatabaseEX24 covers the explore tables arriving on a database that already holds data.
func TestExploreMigrationOnExistingDatabaseEX24(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFS, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= exploreMigration {
			continue
		}
		data, err := fs.ReadFile(migrationFS, migrationDir+"/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		before[migrationDir+"/"+e.Name()] = &fstest.MapFile{Data: data}
	}
	old, err := open(ctx, path, clock.NewManual(t0), before)
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	leanEventsOn(t, old)
	if err := old.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) }); err != nil {
		t.Fatal(err)
	}
	leanEventsOff(t, old)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	closeOnCleanup(t, s)
	if got, err := s.Task(ctx, "t1"); err != nil || got.ID != "t1" {
		t.Fatalf("task after the migration = %+v, %v; want it kept", got, err)
	}
	id := startExploreRun(t, s, project)
	if _, created := upsertFinding(t, s, id, "fp1"); !created {
		t.Fatal("the finding was not created on the migrated database")
	}
}

// TestExploreReadFailuresEX24 covers an unreadable store: a read is an error, never an empty answer.
func TestExploreReadFailuresEX24(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	id := startExploreRun(t, s, project)
	upsertFinding(t, s, id, "fp1")
	if _, err := s.db.ExecContext(ctx, `UPDATE explore_findings SET screenshots = 'nope'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListFindings(ctx, project); err == nil {
		t.Fatal("ListFindings over a corrupt row returned no error")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListFindings(ctx, project); err == nil {
		t.Fatal("ListFindings on a closed store returned no error")
	}
	if _, err := s.LastExploreRun(ctx, project); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("LastExploreRun on a closed store = %v, want a read error", err)
	}
}

// TestExploreWriteFailuresEX24 covers write errors from a missing table.
func TestExploreWriteFailuresEX24(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	id := startExploreRun(t, s, project)
	errRollback := errors.New("roll back")
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.tx.ExecContext(ctx, `DROP TABLE explore_findings`); err != nil {
			return err
		}
		if _, err := tx.tx.ExecContext(ctx, `DROP TABLE explore_runs`); err != nil {
			return err
		}
		if _, err := tx.StartExploreRun(ctx, ExploreRun{Project: project}); err == nil {
			t.Error("StartExploreRun without a table returned no error")
		}
		if err := tx.FinishExploreRun(ctx, id, ExploreRunFinished, ""); err == nil {
			t.Error("FinishExploreRun without a table returned no error")
		}
		if _, _, err := tx.UpsertExploreFinding(ctx, ExploreFinding{Project: project, RunID: id, Fingerprint: "f"}); err == nil {
			t.Error("UpsertExploreFinding without a table returned no error")
		}
		if err := tx.SetFindingTask(ctx, project, "f", "t"); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("SetFindingTask without a table = %v, want a write error", err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("Transition = %v, want the rollback error", err)
	}
}
