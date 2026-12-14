package main

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// TestFreshBase covers SCENARIOS CH-48: a reservation reads origin/<base> after a fetch, and a failed fetch is an
// error, never a stale listing.
func TestFreshBase(t *testing.T) {
	p := config.Project{Name: project, Path: readsDir, Base: baseBranch}
	fetch := freshFetchArgv(p)
	list := []string{gitProgram, "-C", p.Path, "ls-tree", "-r", "--name-only", mirrorRemote + "/" + baseBranch}
	t.Run("CH-48_fetches_then_lists", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(fetch, testutil.Reply{})
		r.Expect(list, testutil.Reply{Stdout: "go.mod\nmigrations/0001_init.sql\n"})
		got, err := freshBase{f: &forges{runner: r}}.BaseFiles(context.Background(), p)
		if err != nil {
			t.Fatalf("BaseFiles: %v", err)
		}
		if diff := cmp.Diff([]string{"go.mod", "migrations/0001_init.sql"}, got); diff != "" {
			t.Errorf("files (-want +got):\n%s", diff)
		}
		r.Done()
	})
	t.Run("CH-48_a_failed_fetch_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(fetch, testutil.Reply{ExitCode: 128, Stderr: "Could not resolve host"})
		if _, err := (freshBase{f: &forges{runner: r}}).BaseFiles(context.Background(), p); err == nil {
			t.Error("BaseFiles after a failed fetch: no error")
		}
		r.Done()
	})
}

// TestFreshClashes covers SCENARIOS CH-57: the clash check lists origin/<base> after a fetch, never a stale ref.
// freshFetchArgv is the fetch a fresh base listing runs first.
func freshFetchArgv(p config.Project) []string {
	return []string{gitProgram, "-C", p.Path, gitFetch, "--quiet", mirrorRemote, p.Base}
}

func TestFreshClashes(t *testing.T) {
	p := config.Project{Name: project, Path: readsDir, Base: baseBranch}
	fetch := freshFetchArgv(p)
	list := []string{gitProgram, "-C", p.Path, "ls-tree", "-r", "--name-only", mirrorRemote + "/" + baseBranch}
	t.Run("CH-57_the_clash_check_fetches_before_it_lists", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(fetch, testutil.Reply{})
		r.Expect(list, testutil.Reply{Stdout: "migrations/0079_a.sql\n"})
		got, err := freshClashes{&forges{runner: r}}.BaseFiles(context.Background(), p)
		if err != nil {
			t.Fatalf("BaseFiles: %v", err)
		}
		if diff := cmp.Diff([]string{"migrations/0079_a.sql"}, got); diff != "" {
			t.Errorf("files (-want +got):\n%s", diff)
		}
		r.Done()
	})
	t.Run("CH-57_a_failed_fetch_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(fetch, testutil.Reply{ExitCode: 128, Stderr: "Could not resolve host"})
		if _, err := (freshClashes{&forges{runner: r}}).BaseFiles(context.Background(), p); err == nil {
			t.Error("BaseFiles after a failed fetch: no error")
		}
		r.Done()
	})
}
