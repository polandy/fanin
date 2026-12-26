package store

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	taskHostMigration = "0121_task_host.sql"
	hostA             = "host-a"
	hostB             = "host-b"
	hostTree          = "/srv/alpha-t1-x"
	hostBranch        = "/srv/alpha:feat/x"
)

// The tasks of the migration test.
const (
	tMoved    = "moved"
	tUnplaced = "unplaced"
	tIdle     = "idle"
	tEnded    = "wrapped-up"
	tLeftover = "leftover"
)

// registerOf registers a resource of task with the locator.
func registerOf(t *testing.T, s *Store, kind model.ResourceKind, locator string, task model.TaskID) {
	t.Helper()
	if err := s.RegisterResource(t.Context(), model.Resource{Kind: kind, Locator: locator, Project: cursorAlpha,
		TaskID: task}); err != nil {
		t.Fatal(err)
	}
}

func place(t *testing.T, s *Store, id model.TaskID, host string) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.PlaceTask(ctx, id, host) })
}

func hostOf(t *testing.T, s *Store, id model.TaskID) string {
	t.Helper()
	got, err := s.Task(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got.Host
}

// TestTaskHost covers the store part of SCENARIOS LD-14: the host is chosen once, read by every task read and
// released with the last worktree and branch of the task.
func TestTaskHost(t *testing.T) {
	t.Run("LD-14_a_chosen_host_is_kept_and_read_everywhere", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2")
		before, err := s.Task(t.Context(), "t1")
		if err != nil || before.Host != "" {
			t.Fatalf("new task host = %q (%v), want none", before.Host, err)
		}
		place(t, s, "t1", hostA)
		place(t, s, "t1", hostA)
		after, err := s.Task(t.Context(), "t1")
		if err != nil || after.Host != hostA || after.Revision != before.Revision {
			t.Errorf("task = host %q revision %d (%v), want %s and revision %d", after.Host, after.Revision, err,
				hostA, before.Revision)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			got, err := tx.Task(ctx, "t1")
			if err != nil || got.Host != hostA {
				t.Errorf("Tx.Task host = %q (%v), want %s", got.Host, err, hostA)
			}
			return nil
		})
		open, err := s.OpenTasks(t.Context())
		if err != nil || len(open) != 2 || open[0].Host != hostA || open[1].Host != "" {
			t.Errorf("OpenTasks = %+v (%v), want t1 on %s and t2 on none", open, err, hostA)
		}
	})
	t.Run("LD-14_another_host_is_refused_while_one_is_kept", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		place(t, s, "t1", hostA)
		err := s.Transition(t.Context(), func(ctx context.Context, tx *Tx) error {
			return tx.PlaceTask(ctx, "t1", hostB)
		})
		if !errors.Is(err, ErrHostKept) || hostOf(t, s, "t1") != hostA {
			t.Errorf("PlaceTask = %v with host %q, want ErrHostKept and %s", err, hostOf(t, s, "t1"), hostA)
		}
	})
	t.Run("LD-14_no_host_and_no_task_are_errors", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		for id, want := range map[model.TaskID]error{"t1": ErrInvalid, usageUnknown: ErrNotFound} {
			host := ""
			if id == usageUnknown {
				host = hostA
			}
			err := s.Transition(t.Context(), func(ctx context.Context, tx *Tx) error { return tx.PlaceTask(ctx, id, host) })
			if !errors.Is(err, want) {
				t.Errorf("PlaceTask(%s, %q) = %v, want %v", id, host, err, want)
			}
		}
	})
}

// TestTaskHostRelease covers the release of SCENARIOS LD-14.
func TestTaskHostRelease(t *testing.T) {
	byID := func(s *Store, locator string) error {
		open, err := s.OpenResources(context.Background(), cursorAlpha)
		if err != nil {
			return err
		}
		for _, r := range open {
			if r.Locator == locator {
				return s.ReleaseResource(context.Background(), r.ID)
			}
		}
		return ErrNotFound
	}
	at := func(kind model.ResourceKind) func(*Store, string) error {
		return func(s *Store, locator string) error { return s.ReleaseResourceAt(context.Background(), kind, locator) }
	}
	for name, release := range map[string][2]func(*Store, string) error{
		"by_id":      {byID, byID},
		"by_locator": {at(model.ResourceWorktree), at(model.ResourceLocalBranch)},
	} {
		t.Run("LD-14_the_last_removal_releases_the_host_"+name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1", "t2")
			place(t, s, "t1", hostA)
			place(t, s, "t2", hostB)
			registerOf(t, s, model.ResourceWorktree, hostTree, "t1")
			registerOf(t, s, model.ResourceLocalBranch, hostBranch, "t1")
			registerOf(t, s, model.ResourcePane, "p1", "t1")
			registerOf(t, s, model.ResourceWorktree, "/srv/alpha-t2-x", "t2")
			if err := release[0](s, hostTree); err != nil {
				t.Fatal(err)
			}
			if got := hostOf(t, s, "t1"); got != hostA {
				t.Errorf("host = %q while the branch is left on it, want %s", got, hostA)
			}
			if err := release[1](s, hostBranch); err != nil {
				t.Fatal(err)
			}
			if a, b := hostOf(t, s, "t1"), hostOf(t, s, "t2"); a != "" || b != hostB {
				t.Errorf("hosts = %q, %q, want t1 released and t2 on %s", a, b, hostB)
			}
		})
	}
	t.Run("LD-14_a_branch_released_before_its_worktree_keeps_the_host", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		place(t, s, "t1", hostA)
		registerOf(t, s, model.ResourceWorktree, hostTree, "t1")
		registerOf(t, s, model.ResourceLocalBranch, hostBranch, "t1")
		if err := at(model.ResourceLocalBranch)(s, hostBranch); err != nil {
			t.Fatal(err)
		}
		if got := hostOf(t, s, "t1"); got != hostA {
			t.Errorf("host = %q with a worktree on it, want %s", got, hostA)
		}
	})
	t.Run("LD-14_a_pane_never_releases_the_host", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		place(t, s, "t1", hostA)
		registerOf(t, s, model.ResourcePane, "p1", "t1")
		if err := byID(s, "p1"); err != nil {
			t.Fatal(err)
		}
		if got := hostOf(t, s, "t1"); got != hostA {
			t.Errorf("host = %q after its pane closed, want %s", got, hostA)
		}
	})
	t.Run("LD-14_a_failed_removal_keeps_the_host", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		place(t, s, "t1", hostA)
		registerOf(t, s, model.ResourceWorktree, hostTree, "t1")
		open, err := s.OpenResources(t.Context(), cursorAlpha)
		if err != nil || len(open) != 1 {
			t.Fatalf("open = %v (%v)", open, err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.MarkResource(ctx, open[0].ID, "host unreachable")
			return err
		})
		if got := hostOf(t, s, "t1"); got != hostA {
			t.Errorf("host = %q, want %s kept", got, hostA)
		}
	})
}

// TestTreeOwner covers the owner lookup of SCENARIOS LD-14: the open worktree that holds a directory names its task.
func TestTreeOwner(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1", "t2")
	place(t, s, "t1", hostA)
	registerOf(t, s, model.ResourceWorktree, hostTree, "t1")
	registerOf(t, s, model.ResourceLocalBranch, "/srv/branch", "t2")
	registerOf(t, s, model.ResourceWorktree, "/srv/freed", "t2")
	if err := s.ReleaseResourceAt(t.Context(), model.ResourceWorktree, "/srv/freed"); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]model.TaskID{hostTree: "t1", hostTree + "/docs/dev": "t1", hostTree + "-2": "",
		"/srv/freed": "", "/srv/branch": "", "/srv": ""} {
		t.Run("LD-14_owner_of_"+filepath.Base(dir), func(t *testing.T) {
			got, ok, err := s.TreeOwner(t.Context(), dir)
			if err != nil || ok != (want != "") || got.ID != want {
				t.Errorf("TreeOwner(%s) = %q %v %v, want %q", dir, got.ID, ok, err, want)
			}
			if want != "" && got.Host != hostA {
				t.Errorf("owner host = %q, want %s", got.Host, hostA)
			}
		})
	}
}

// TestTaskHosts covers SCENARIOS LD-14: the kept hosts are listed once each.
func TestTaskHosts(t *testing.T) {
	t.Run("LD-14_the_kept_hosts_are_listed_once", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2", "t3", "t4")
		place(t, s, "t1", hostB)
		place(t, s, "t2", hostA)
		place(t, s, "t3", hostB)
		got, err := s.TaskHosts(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{hostA, hostB}, got); diff != "" {
			t.Errorf("TaskHosts (-want +got):\n%s", diff)
		}
	})
}

// TestTaskHostMigration covers the migration of SCENARIOS LD-14 on a store with running tasks.
func TestTaskHostMigration(t *testing.T) {
	t.Run("LD-14_the_newest_runs_host_is_taken", taskHostMigrated)
}

func taskHostMigrated(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "fanin.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFS, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= taskHostMigration {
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
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := old.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{tMoved, tUnplaced, tIdle, tEnded, tLeftover} {
		insertPreRankTask(t, old, id, cursorAlpha, "", false, t0)
	}
	exec(`UPDATE tasks SET state = 'running' WHERE id IN ('moved', 'unplaced')`)
	exec(`UPDATE tasks SET state = 'done' WHERE id IN ('wrapped-up', 'leftover')`)
	for _, r := range []struct {
		task   string
		number int
		host   string
	}{{tMoved, 1, hostA}, {tMoved, 2, hostB}, {tUnplaced, 1, ""}, {tEnded, 1, hostA}, {tLeftover, 1, hostA}} {
		exec(`INSERT INTO runs (id, task_id, number, slot, branch, token, state, result, started_at, ended_at, host,
			fix_rounds, review_nudges, stalls, input_tokens, output_tokens, total_tokens)
			VALUES (?, ?, ?, 1, '', '', 'failed', '', 0, 0, ?, 0, 0, 0, 0, 0, 0)`, r.task+"-"+string(rune('0'+r.number)), r.task, r.number,
			r.host)
	}
	exec(`INSERT INTO resources (kind, locator, project, task_id, created_at) VALUES ('worktree', ?, ?, 'leftover', 0)`,
		hostTree, cursorAlpha)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	closeOnCleanup(t, s)
	got := map[string]string{}
	for _, id := range []string{tMoved, tUnplaced, tIdle, tEnded, tLeftover} {
		got[id] = hostOf(t, s, model.TaskID(id))
	}
	want := map[string]string{tMoved: hostB, tUnplaced: "", tIdle: "", tEnded: "", tLeftover: hostA}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("hosts (-want +got):\n%s", diff)
	}
}

// The tasks of the pin migration test.
const (
	pinMigration = "0123"
	hostLocal    = "local"
	tTree        = "tree"
	tBranchOnly  = "branch-only"
	tFreed       = "freed"
	tNoRun       = "no-run"
	tFar         = "far"
	tNext        = "next"
	pinBranch    = "feat/pin"
	// A run that never launched has no pane and no host, wherever it was to start.
	tNeverLaunched  = "never-launched"
	tFarThenNever   = "far-then-never"
	tLocalThenNever = "local-then-never"
	tFarThenLocal   = "far-then-local"
	pinPane         = "p1"
	insertPinRun    = `INSERT INTO runs (id, task_id, number, slot, branch, token, state, result, started_at,
		ended_at, host, pane, fix_rounds, review_nudges, stalls, input_tokens, output_tokens, total_tokens)
		VALUES (?, ?, ?, 1, ?, '', 'failed', '', 0, 0, ?, ?, 0, 0, 0, 0, 0, 0)`
)

// pinRun is a run of the pin migration test; one without a pane never launched.
type pinRun struct{ host, pane string }

// TestTaskHostPinMigration covers the store of SCENARIOS LD-14 that migration 0121 left without a host: a task that
// still has a worktree or a local branch keeps the host of its newest run that launched, `local` for the control
// host; a run that never launched proves no host.
func TestTaskHostPinMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, pinMigration))
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	ids := []string{tTree, tBranchOnly, tFreed, tNoRun, tFar, tNext, tNeverLaunched, tFarThenNever, tLocalThenNever,
		tFarThenLocal}
	createTasks(t, old, ids...)
	onLocal, onFar, never := pinRun{pane: pinPane}, pinRun{host: hostB, pane: pinPane}, pinRun{}
	for id, runs := range map[string][]pinRun{tTree: {onLocal}, tBranchOnly: {onLocal}, tFreed: {onLocal}, tFar: {onLocal},
		tNeverLaunched: {never}, tFarThenNever: {onFar, never}, tLocalThenNever: {onLocal, never},
		tFarThenLocal: {onFar, onLocal, never}} {
		for i, r := range runs {
			if _, err := old.db.ExecContext(ctx, insertPinRun, id+"-"+strconv.Itoa(i+1), id, i+1, pinBranch+"-"+id,
				r.host, r.pane); err != nil {
				t.Fatal(err)
			}
		}
	}
	mustTx(t, old, func(ctx context.Context, tx *Tx) error { return tx.SetTaskBranch(ctx, tTree, pinBranch) })
	for _, id := range []string{tTree, tFreed, tNoRun, tFar, tNeverLaunched, tFarThenNever, tLocalThenNever, tFarThenLocal} {
		registerOf(t, old, model.ResourceWorktree, "/srv/"+id, model.TaskID(id))
	}
	registerOf(t, old, model.ResourceLocalBranch, "/srv/alpha:feat/only", tBranchOnly)
	if err := old.ReleaseResourceAt(ctx, model.ResourceWorktree, "/srv/"+tFreed); err != nil {
		t.Fatal(err)
	}
	mustExec(t, old.db, "UPDATE tasks SET host = '' WHERE id != '"+tFar+"'")
	mustExec(t, old.db, "UPDATE tasks SET host = '"+hostA+"' WHERE id = '"+tFar+"'")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	closeOnCleanup(t, s)
	got := map[string]string{}
	for _, id := range ids {
		got[id] = hostOf(t, s, model.TaskID(id))
	}
	want := map[string]string{tTree: hostLocal, tBranchOnly: hostLocal, tFreed: "", tNoRun: "", tFar: hostA,
		tNext: "", tNeverLaunched: "", tFarThenNever: hostB, tLocalThenNever: hostLocal, tFarThenLocal: hostLocal}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("LD-14: hosts after the migration (-want +got):\n%s", diff)
	}
	if got, err := s.BranchHost(ctx, project, pinBranch, tNext); err != nil || got != hostLocal {
		t.Errorf("LD-14: BranchHost of a branch in a worktree on the control host = %q %v, want %q", got, err, hostLocal)
	}
	if err := s.ReleaseResourceAt(ctx, model.ResourceWorktree, "/srv/"+tTree); err != nil {
		t.Fatal(err)
	}
	if got := hostOf(t, s, tTree); got != "" {
		t.Errorf("LD-14: host after the worktree is released = %q, want it free", got)
	}
}

// TestBranchHost covers the continued branch of SCENARIOS LD-14: an open worktree with the branch names the host.
func TestBranchHost(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "byrow", "byrun", "bytask", "freed", "self")
	for _, id := range []model.TaskID{"byrow", "byrun", "bytask", "freed", "self"} {
		place(t, s, id, hostA)
		registerOf(t, s, model.ResourceWorktree, "/srv/"+string(id), id)
	}
	registerOf(t, s, model.ResourceLocalBranch, "/srv/alpha:feat/row", "byrow")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for id, branch := range map[model.TaskID]string{"bytask": "feat/task", "freed": "feat/gone", "self": "feat/self"} {
			if err := tx.SetTaskBranch(ctx, id, branch); err != nil {
				return err
			}
		}
		return tx.CreateRun(ctx, model.Run{ID: "byrun-1", TaskID: "byrun", Number: 1, Slot: 1, Branch: "feat/run"})
	})
	if err := s.ReleaseResourceAt(t.Context(), model.ResourceWorktree, "/srv/freed"); err != nil {
		t.Fatal(err)
	}
	for branch, want := range map[string]string{"feat/row": hostA, "feat/run": hostA, "feat/task": hostA, "feat/gone": "",
		"feat/self": "", "feat/none": ""} {
		if got, err := s.BranchHost(t.Context(), project, branch, "self"); err != nil || got != want {
			t.Errorf("LD-14: BranchHost(%s) = %q %v, want %q", branch, got, err, want)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func() error{
		"BranchHost": func() error { _, err := s.BranchHost(context.Background(), cursorAlpha, "x", "self"); return err },
		"TreeOwner":  func() error { _, _, err := s.TreeOwner(context.Background(), "/srv/x"); return err },
		"TaskHosts":  func() error { _, err := s.TaskHosts(context.Background()); return err },
		"release":    func() error { return s.ReleaseResource(context.Background(), 1) },
	} {
		if read() == nil {
			t.Errorf("LD-14: %s on a closed store = nil, want an error", name)
		}
	}
}
