package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/runtmp"
	"github.com/polandy/fanin/internal/storetest"
)

const ownersFile = "owner-paths.txt"

func permProject(t *testing.T, owners string) config.Project {
	t.Helper()
	dir := t.TempDir()
	if owners != "" {
		if err := os.WriteFile(filepath.Join(dir, ownersFile), []byte(owners), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := config.Project{Name: "quill", Path: dir, WorktreeDir: filepath.Join(dir, "trees"),
		Quality: &config.Quality{GuardPaths: []string{"quality/baseline.json"}}}
	p.Gate.OwnerPathsFile = ownersFile
	return p
}

// see SCENARIOS PM-13
func TestGuardedGlobs(t *testing.T) {
	t.Run("PM-13_guard_lists_owner_paths_and_the_list_itself", func(t *testing.T) {
		got, err := guardedGlobs(permProject(t, "# owner\ninternal/gate/**\n"))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"internal/gate/**", ownersFile, "quality/baseline.json", ".claude/"} {
			if !slices.Contains(got, want) {
				t.Errorf("guarded = %q, lacks %q", got, want)
			}
		}
	})
	t.Run("PM-13_missing_list_guards_its_name", func(t *testing.T) {
		got, err := guardedGlobs(permProject(t, ""))
		if err != nil || !slices.Contains(got, ownersFile) {
			t.Errorf("guarded = %q, %v; want the list's name", got, err)
		}
	})
	t.Run("PM-13_unreadable_list_is_an_error", func(t *testing.T) {
		p := permProject(t, "")
		if err := os.Mkdir(filepath.Join(p.Path, ownersFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := guardedGlobs(p); err == nil {
			t.Error("a list that is a directory gave no error")
		}
	})
}

// see SCENARIOS PM-12, PM-14
func TestRunPlaces(t *testing.T) {
	st := storetest.Open(t, clock.NewManual(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)))
	run := model.Run{ID: "quill-1-run-1", TaskID: "quill-1"}
	hostErr := errors.New("no such host")
	hosts := func(string) (runtime.Runner, error) { return nil, hostErr }
	t.Run("PM-12_local_run_gets_its_directories", func(t *testing.T) {
		p := permProject(t, "")
		temp := runtmp.Dirs{Base: t.TempDir(), UID: os.Getuid()}
		places := runPlaces(config.Config{Projects: []config.Project{p}}, st, temp, hosts)
		pl, resolve, err := places(t.Context(), run, model.Task{ID: run.TaskID, Project: p.Name, Title: "x"}, "/srv/wt")
		if err != nil || resolve == nil || pl.Cwd != "/srv/wt" || pl.Worktree == "" || pl.Scratch == "" ||
			!slices.Contains(pl.Guarded, ownersFile) {
			t.Errorf("places = %+v, %v, %v; want the run's directories", pl, resolve != nil, err)
		}
	})
	t.Run("PM-14_unknown_project_is_an_error", func(t *testing.T) {
		places := runPlaces(config.Config{}, st, nil, hosts)
		if _, _, err := places(t.Context(), run, model.Task{ID: run.TaskID, Project: ownersFile}, ""); !errors.Is(err, errNoProject) {
			t.Errorf("err = %v, want errNoProject", err)
		}
	})
	t.Run("PM-14_unreachable_host_is_an_error", func(t *testing.T) {
		p := permProject(t, "")
		places := runPlaces(config.Config{Projects: []config.Project{p}}, st, nil, hosts)
		task := model.Task{ID: run.TaskID, Project: p.Name, Title: "x", Host: hostNUC}
		if _, _, err := places(t.Context(), run, task, ""); !errors.Is(err, hostErr) {
			t.Errorf("err = %v, want the host error", err)
		}
	})
	t.Run("PM-14_remote_host_resolves_there", func(t *testing.T) {
		p := permProject(t, "")
		remote := func(string) (runtime.Runner, error) { return failingRunner{}, nil }
		places := runPlaces(config.Config{Projects: []config.Project{p}}, st, nil, remote)
		task := model.Task{ID: run.TaskID, Project: p.Name, Title: "x", Host: hostNUC}
		_, resolve, err := places(t.Context(), run, task, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := resolve(t.Context(), []string{"/srv/wt"}); !errors.Is(err, allowrule.ErrResolve) {
			t.Errorf("resolve = %v, want the host runner's error", err)
		}
	})
	t.Run("PM-13_unreadable_owner_list_is_an_error", func(t *testing.T) {
		p := permProject(t, "")
		if err := os.Mkdir(filepath.Join(p.Path, ownersFile), 0o700); err != nil {
			t.Fatal(err)
		}
		places := runPlaces(config.Config{Projects: []config.Project{p}}, st, nil, hosts)
		if _, _, err := places(t.Context(), run, model.Task{ID: run.TaskID, Project: p.Name}, ""); err == nil {
			t.Error("an unreadable owner list gave places")
		}
	})
}

// failingRunner refuses every command, as an unreachable host does.
type failingRunner struct{}

func (failingRunner) Run(context.Context, runtime.Cmd) (runtime.Result, error) {
	return runtime.Result{}, errors.New("ssh: connect refused")
}
