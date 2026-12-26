package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/runtmp"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/storetest"
)

const ownersFile = "owner-paths.txt"

func permProject(t *testing.T) config.Project {
	t.Helper()
	dir := t.TempDir()
	p := config.Project{Name: "quill", Path: dir, Base: baseBranch, WorktreeDir: filepath.Join(dir, "trees"),
		Quality: &config.Quality{GuardPaths: []string{"quality/baseline.json"}}}
	p.Gate.OwnerPathsFile = ownersFile
	return p
}

// owners is a base branch whose owner-path list is body, or that lacks one when err is set.
func owners(body string, err error) baseFile {
	return func(_ context.Context, p config.Project, path string) ([]byte, error) {
		if err != nil {
			return nil, err
		}
		if path != ownersFile || p.Base != baseBranch {
			return nil, forge.ErrNotFound
		}
		return []byte(body), nil
	}
}

// see SCENARIOS PM-13
func TestGuardedGlobs(t *testing.T) {
	t.Run("PM-13_guard_lists_owner_paths_and_the_list_itself", func(t *testing.T) {
		got, err := guardedGlobs(t.Context(), permProject(t), owners("# owner\ninternal/gate/**\n", nil))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"internal/gate/**", ownersFile, "quality/baseline.json", ".claude/"} {
			if !slices.Contains(got, want) {
				t.Errorf("guarded = %q, lacks %q", got, want)
			}
		}
	})
	t.Run("PM-13_list_missing_on_the_base_branch_is_an_error", func(t *testing.T) {
		if got, err := guardedGlobs(t.Context(), permProject(t), owners("", forge.ErrNotFound)); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("guarded = %q, %v; want the missing list's error", got, err)
		}
	})
	t.Run("PM-13_invalid_list_is_an_error", func(t *testing.T) {
		if _, err := guardedGlobs(t.Context(), permProject(t), owners("[x]\n", nil)); err == nil {
			t.Error("an invalid list gave no error")
		}
	})
	t.Run("PM-13_no_list_configured_guards_the_built_in_paths", func(t *testing.T) {
		p := permProject(t)
		p.Gate.OwnerPathsFile = ""
		got, err := guardedGlobs(t.Context(), p, owners("", errors.New("not read")))
		if err != nil || !slices.Contains(got, ".claude/") || slices.Contains(got, ownersFile) {
			t.Errorf("guarded = %q, %v; want the built-in lists only", got, err)
		}
	})
	t.Run("PM-13_without_a_forge_the_list_is_an_error", func(t *testing.T) {
		if _, err := guardedGlobs(t.Context(), permProject(t), baseFileOf(nil)); !errors.Is(err, errNoForge) {
			t.Errorf("err = %v, want errNoForge", err)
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
		p := permProject(t)
		temp := runtmp.Dirs{Base: t.TempDir(), UID: os.Getuid()}
		places := runPlaces(config.Config{Projects: []config.Project{p}}, st, temp, hosts, owners("x/**\n", nil))
		pl, host, err := places(t.Context(), run, model.Task{ID: run.TaskID, Project: p.Name, Title: "x"}, "/srv/wt")
		if err != nil || host.Resolve == nil || host.List == nil || pl.Cwd != "/srv/wt" || pl.Worktree == "" || pl.Scratch == "" ||
			!slices.Contains(pl.Guarded, ownersFile) {
			t.Errorf("places = %+v, %v, %v; want the run's directories", pl, host.Resolve != nil, err)
		}
	})
	t.Run("PM-14_unknown_project_is_an_error", func(t *testing.T) {
		places := runPlaces(config.Config{}, st, nil, hosts, owners("x/**\n", nil))
		if _, _, err := places(t.Context(), run, model.Task{ID: run.TaskID, Project: ownersFile}, ""); !errors.Is(err, errNoProject) {
			t.Errorf("err = %v, want errNoProject", err)
		}
	})
	t.Run("PM-14_unreachable_host_is_an_error", func(t *testing.T) {
		p := permProject(t)
		places := runPlaces(config.Config{Projects: []config.Project{p}}, st, nil, hosts, owners("x/**\n", nil))
		task := model.Task{ID: run.TaskID, Project: p.Name, Title: "x", Host: hostNUC}
		if _, _, err := places(t.Context(), run, task, ""); !errors.Is(err, hostErr) {
			t.Errorf("err = %v, want the host error", err)
		}
	})
	t.Run("PM-14_remote_host_resolves_there", func(t *testing.T) {
		p := permProject(t)
		remote := func(string) (runtime.Runner, error) { return failingRunner{}, nil }
		places := runPlaces(config.Config{Projects: []config.Project{p}}, st, nil, remote, owners("x/**\n", nil))
		task := model.Task{ID: run.TaskID, Project: p.Name, Title: "x", Host: hostNUC}
		_, host, err := places(t.Context(), run, task, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := host.Resolve(t.Context(), []string{"/srv/wt"}); !errors.Is(err, allowrule.ErrResolve) {
			t.Errorf("resolve = %v, want the host runner's error", err)
		}
	})
	t.Run("PM-13_unreadable_owner_list_is_an_error", func(t *testing.T) {
		p := permProject(t)
		places := runPlaces(config.Config{Projects: []config.Project{p}}, st, nil, hosts, owners("", forge.ErrNotFound))
		if _, _, err := places(t.Context(), run, model.Task{ID: run.TaskID, Project: p.Name}, ""); err == nil {
			t.Error("an owner list missing on the base branch gave places")
		}
	})
}

// failingRunner refuses every command, as an unreachable host does.
type failingRunner struct{}

func (failingRunner) Run(context.Context, runtime.Cmd) (runtime.Result, error) {
	return runtime.Result{}, errors.New("ssh: connect refused")
}

// fileForge serves repo files keyed repo@ref:path.
type fileForge struct {
	forge.Forge
	files map[string]string
}

func (f fileForge) File(_ context.Context, repo, ref, path string) ([]byte, error) {
	body, ok := f.files[repo+"@"+ref+":"+path]
	if !ok {
		return nil, forge.ErrNotFound
	}
	return []byte(body), nil
}

// see SCENARIOS PM-13
func TestReleaseFilesAreGuarded(t *testing.T) {
	guarded, err := guardedGlobs(t.Context(), permProject(t), owners("", nil))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	pl := allowrule.Places{Cwd: root + "/wt", Worktree: root + "/wt", Scratch: root + "/run", Guarded: guarded}
	for _, d := range []string{pl.Worktree + "/sub", pl.Worktree + "/rel", pl.Scratch} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"sub/notes.md", "rel/CHANGELOG.md"} {
		if err := os.WriteFile(filepath.Join(pl.Worktree, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, cmd := range []string{"rm sub/notes.md", "rm -r sub", "rm -rf sub", "mv sub/notes.md sub/n.md", "mv sub other"} {
		if !allowrule.Moves(t.Context(), "Bash", cmd, pl, allowrule.Local) {
			t.Errorf("PM-12: %q refused with the guarded list fanind builds", cmd)
		}
	}
	for _, cmd := range []string{"rm -r rel", "mv rel " + pl.Scratch + "/rel", "rm -f rel/changelog.md", "rm -f makefile"} {
		if allowrule.Moves(t.Context(), "Bash", cmd, pl, allowrule.Local) {
			t.Errorf("PM-13: %q allowed, want it refused", cmd)
		}
	}
	remote := allowrule.OnHost(dirRunner{})
	if !allowrule.Moves(t.Context(), "Bash", "rm sub/notes.md", pl, remote) {
		t.Fatal("rm sub/notes.md refused through the host script; the rig allows no remote rm")
	}
	for _, g := range sched.ReleaseFiles {
		name := strings.ReplaceAll(strings.TrimPrefix(g, "**/"), "*", ".md")
		dir := strings.ReplaceAll(strings.TrimPrefix(g, "**/"), "*", ".d")
		for _, d := range []string{dir, "sub/" + dir} {
			if err := os.MkdirAll(filepath.Join(pl.Worktree, d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for _, cmd := range []string{"rm " + name, "rm -f sub/" + name, "rm -rf sub/" + name,
			"mv " + pl.Scratch + "/x " + name, "mv -f sub/" + name + " " + pl.Scratch + "/x", "rm -f " + strings.ToLower(name),
			"rm " + dir + "/x.md", "rm -f sub/" + dir + "/x.md", "mv sub/notes.md " + dir + "/x.md"} {
			t.Run("PM-13_"+cmd, func(t *testing.T) {
				if allowrule.Moves(t.Context(), "Bash", cmd, pl, allowrule.Local) {
					t.Errorf("%q allowed on fanind's host, want it refused for %s", cmd, g)
				}
				if allowrule.Moves(t.Context(), "Bash", cmd, pl, remote) {
					t.Errorf("%q allowed through the host script, want it refused for %s", cmd, g)
				}
			})
		}
	}
}

// see SCENARIOS PM-13
func TestSecretsAreGuarded(t *testing.T) {
	guarded, err := guardedGlobs(t.Context(), permProject(t), owners("", nil))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	pl := allowrule.Places{Cwd: root + "/wt", Worktree: root + "/wt", Scratch: root + "/run", Guarded: guarded}
	for _, d := range []string{"/sub", "/keys", "/nest/.claude"} {
		if err := os.MkdirAll(pl.Worktree+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(pl.Scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"sub/notes.md", "keys/.env"} {
		if err := os.WriteFile(filepath.Join(pl.Worktree, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !allowrule.Moves(t.Context(), "Bash", "mv sub/notes.md sub/n.md", pl, allowrule.Local) {
		t.Fatal("mv sub/notes.md sub/n.md refused; the rig allows no plain mv")
	}
	for _, cmd := range []string{"rm -f .env", "rm -f sub/.env.prod", "rm -f sub/a.key", "rm -f x.pem",
		"rm -f nest/.claude/settings.json", "rm -rf nest/.claude", "rm -r keys", "mv keys " + pl.Scratch + "/keys",
		"mv sub/notes.md sub/.env", "mv sub/notes.md nest/.claude/n.md", "mv -f sub/a.key " + pl.Scratch + "/a"} {
		if allowrule.Moves(t.Context(), "Bash", cmd, pl, allowrule.Local) {
			t.Errorf("PM-13: %q allowed, want a secret-like or .claude path refused", cmd)
		}
	}
}

// dirRunner answers the host resolve script from this host's file system: per path its name when it is a directory.
type dirRunner struct{}

func (dirRunner) Run(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
	var b strings.Builder
	for _, p := range c.Argv[4:] {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			b.WriteString(p)
		}
		b.WriteString("\n")
	}
	return runtime.Result{Stdout: []byte(b.String())}, nil
}

// see SCENARIOS PM-13
func TestBaseFileOf(t *testing.T) {
	t.Run("PM-13_owner_list_is_read_from_the_base_branch", func(t *testing.T) {
		fg, p := assetRig(t, fileForge{files: map[string]string{"o/r@" + baseBranch + ":" + ownersFile: "internal/gate/**\n"}}, 1)
		p.Gate.OwnerPathsFile = ownersFile
		got, err := guardedGlobs(t.Context(), p, baseFileOf(fg))
		if err != nil || !slices.Contains(got, "internal/gate/**") {
			t.Errorf("guarded = %q, %v; want the base branch's globs", got, err)
		}
	})
	t.Run("PM-13_forge_that_cannot_read_files_is_an_error", func(t *testing.T) {
		fg, p := assetRig(t, &assetForge{}, 0)
		if _, err := baseFileOf(fg)(t.Context(), p, ownersFile); !errors.Is(err, errNoForge) {
			t.Errorf("err = %v, want errNoForge", err)
		}
	})
	t.Run("PM-13_unknown_project_is_an_error", func(t *testing.T) {
		fg, p := assetRig(t, &assetForge{}, 0)
		p.Name = "unknown"
		if _, err := baseFileOf(fg)(t.Context(), p, ownersFile); !errors.Is(err, forge.ErrUnknownProject) {
			t.Errorf("err = %v, want the unknown project", err)
		}
	})
}
