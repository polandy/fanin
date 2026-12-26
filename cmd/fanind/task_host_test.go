package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/guard"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	thProject = "gamma"
	thHostA   = "host-a"
	thHostB   = "host-b"
	thTrees   = "/srv/trees"
	thHere    = "here"
	// The tasks on host A, host B and here.
	thTask1 = "gamma-1"
	thTask2 = "gamma-2"
	thTask3 = "gamma-3"
)

// thSpy is fanind's own runner; it records each command with the worker host whose address it names.
type thSpy struct {
	mu    sync.Mutex
	calls []string
	lines []string
	head  string
	// ahead answers each commit count but the upstream's, which cannot be read; empty answers none.
	ahead string
}

func (s *thSpy) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	line, at := strings.Join(cmd.Argv, " "), thHere
	for _, h := range []string{thHostA, thHostB} {
		if strings.Contains(line, thAddress(h)) {
			at = h
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls, s.lines = append(s.calls, at), append(s.lines, line)
	if s.ahead != "" && strings.Contains(line, "rev-list --count") {
		if strings.Contains(line, "@{u}") {
			return runtime.Result{}, errHG
		}
		return runtime.Result{Stdout: []byte(s.ahead + "\n")}, nil
	}
	if strings.Contains(line, "symbolic-ref") || strings.Contains(line, "--show-current") {
		return runtime.Result{Stdout: []byte(s.head + "\n")}, nil
	}
	return runtime.Result{}, nil
}

// took returns the places called since the last took, each once.
func (s *thSpy) took() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.calls
	s.calls = nil
	slices.Sort(out)
	return slices.Compact(out)
}

func thAddress(host string) string { return "w@" + host + ".example.org" }

func thTree(id model.TaskID) string { return thTrees + "/" + string(id) + "-x" }

// thRig is the wired daemon side of one project whose tasks run on host A, host B and here.
type thRig struct {
	sd    sched.Deps
	fg    *forges
	st    *store.Store
	p     config.Project
	spy   *thSpy
	tasks map[model.TaskID]model.Task
}

func newTHRig(t *testing.T) thRig {
	t.Helper()
	cfg := config.Config{Store: filepath.Join(t.TempDir(), "fanin.db"), Hosts: map[string]config.Host{},
		Forges: map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		Projects: []config.Project{{Name: thProject, Path: hgClone, WorktreeDir: thTrees, Base: baseBranch,
			Host: thHostA, Forge: "gh", Loop: config.LoopFanin},
			// Another project wires host B.
			{Name: "delta", Path: "/srv/src/delta", Base: baseBranch, Host: thHostB, Forge: "gh", Loop: config.LoopFanin}}}
	for _, h := range []string{thHostA, thHostB} {
		cfg.Hosts[h] = config.Host{Name: h, Address: thAddress(h), FaninPath: "/opt/bin/fanin", Workdir: "/srv/work", TunnelPort: 7421}
		if err := os.MkdirAll(filepath.Join(filepath.Dir(cfg.Store), StateDir, config.DefaultMirrorDirPrefix+h, thProject+".git"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r := thRig{st: storetest.Open(t, clock.NewManual(t0)), p: cfg.Projects[0], spy: &thSpy{head: hgBranch},
		tasks: map[model.TaskID]model.Task{}}
	for id, host := range map[model.TaskID]string{thTask1: thHostA, thTask2: thHostB, thTask3: config.HostLocal} {
		if err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: thProject, Title: "x", Prompt: "p", Shape: model.ShapePR}); err != nil {
				return err
			}
			return tx.PlaceTask(ctx, id, host)
		}); err != nil {
			t.Fatal(err)
		}
		if err := r.st.RegisterResource(t.Context(), model.Resource{Kind: model.ResourceWorktree, Locator: thTree(id),
			Project: thProject, TaskID: id}); err != nil {
			t.Fatal(err)
		}
		task, err := r.st.Task(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		r.tasks[id] = task
	}
	d := deps{getenv: func(string) string { return "" }, clock: clock.NewManual(t0), runner: r.spy,
		workers: func(config.Config, *slog.Logger) (runtime.WorkerRuntime, sched.Picker) {
			return idleWorkers{}, idleWorkers{}
		}}
	var err error
	if r.sd, r.fg, err = schedDepsForges(cfg, r.st, nil, slog.New(slog.DiscardHandler), d); err != nil {
		t.Fatal(err)
	}
	return r
}

// thRuns answers the guard with a run of task.
type thRuns struct{ task model.Task }

func (r thRuns) Current(context.Context, model.RunID, string) (model.Run, model.Task, error) {
	return model.Run{ID: "r1", TaskID: r.task.ID, Branch: hgBranch}, r.task, nil
}

type thVerify struct{}

func (thVerify) OwnerHint(context.Context, model.RunID, string) string { return "" }

func (thVerify) Run(context.Context, model.RunID, string) (faninmcp.VerifyResult, error) {
	return faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}, nil
}

// thForge names the merged head branch and deletes nothing.
type thForge struct{}

func (thForge) HeadBranch(context.Context, config.Project, int) (string, error) { return hgBranch, nil }

func (thForge) DeleteBranch(context.Context, config.Project, string) error { return nil }

// TestTwoTasksReachOnlyTheirOwnHost covers SCENARIOS LD-14: tasks of one project with the same clone and
// worktree_dir on different hosts never touch each other's host, nor this one's files.
func TestTwoTasksReachOnlyTheirOwnHost(t *testing.T) {
	r := newTHRig(t)
	places := map[model.TaskID]string{thTask1: thHostA, thTask2: thHostB, thTask3: thHere}
	for name, call := range map[string]func(ctx context.Context, p config.Project, task model.Task) error{
		"git_in_the_worktree": func(ctx context.Context, _ config.Project, task model.Task) error {
			_, err := r.sd.Branches.(sched.TreeHeads).Head(ctx, thTree(task.ID))
			return err
		},
		"git_in_the_clone": func(ctx context.Context, p config.Project, _ model.Task) error {
			_, err := r.sd.Unpushed.Unpushed(ctx, p, hgBranch)
			return err
		},
		"base_file_in_the_clone": func(ctx context.Context, p config.Project, _ model.Task) error {
			_, err := r.sd.Branches.(sched.BaseFileReader).BaseFile(ctx, p, ".fanin/owner-paths")
			return err
		},
		"hygiene_in_the_clone": func(ctx context.Context, p config.Project, _ model.Task) error {
			_, err := sched.RunnerOn(r.fg.treeRunner(), p).Run(ctx, gitIn(p.Path, "worktree", "list"))
			return err
		},
		"guard": func(ctx context.Context, _ config.Project, task model.Task) error {
			g, err := guard.New(guard.Deps{Config: r.sd.Config, Runs: thRuns{task}, Verify: thVerify{}, Runner: r.fg.treeRunner(), OnHost: sched.OnTaskHost,
				Tree: sched.WorktreeOf(r.st), Log: slog.New(slog.DiscardHandler)})
			if err != nil {
				return err
			}
			_, err = g.Command(ctx, "r1", "tok", "git commit -m 'feat: x'")
			return err
		},
		"push_guard": func(ctx context.Context, _ config.Project, task model.Task) error {
			return mergecheck.Check(ctx, r.fg.treeRunner(), thTree(task.ID), mergecheck.All)
		},
		"maintain_setup": func(ctx context.Context, p config.Project, task model.Task) error {
			p.VerifyRun = &config.VerifyRun{Maintain: config.VerifyMaintain{Setup: "make deps"}}
			return r.sd.Installer.Install(ctx, p, thTree(task.ID))
		},
		"branch_removal": func(ctx context.Context, p config.Project, _ model.Task) error {
			return r.sd.Worktrees.DeleteBranch(ctx, p, hgBranch)
		},
		"worktree_adoption": func(ctx context.Context, p config.Project, task model.Task) error {
			return r.sd.Worktrees.Adoptable(ctx, p, thTree(task.ID))
		},
	} {
		for id, want := range places {
			t.Run("LD-14_"+name+"_of_the_task_on_"+want, func(t *testing.T) {
				r.spy.took()
				if err := call(t.Context(), sched.OnTaskHost(r.p, r.tasks[id]), r.tasks[id]); err != nil {
					t.Fatal(err)
				}
				if diff := cmp.Diff([]string{want}, r.spy.took()); diff != "" {
					t.Errorf("called (-want +got):\n%s", diff)
				}
			})
		}
	}
	for id, want := range map[model.TaskID]string{thTask1: thHostA, thTask2: thHostB} {
		t.Run("LD-14_push_fetches_from_"+want, func(t *testing.T) {
			r.spy.took()
			if _, err := r.fg.treeRunner().Run(t.Context(), gitIn(thTree(id), gitPush, mirrorRemote, "HEAD:refs/heads/"+hgBranch)); err != nil {
				t.Fatal(err)
			}
			if got := r.spy.took(); !slices.Equal(got, []string{thHere, want}) {
				t.Errorf("called %v, want %s and the mirror here", got, want)
			}
		})
		t.Run("LD-14_skills_go_to_"+want, func(t *testing.T) {
			r.spy.took()
			if _, err := r.sd.Skills.Provision(t.Context(), thTree(id), hgSkill); err != nil {
				t.Fatal(err)
			}
			if got := r.spy.took(); !slices.Equal(got, []string{want}) {
				t.Errorf("called %v, want only %s", got, want)
			}
		})
		t.Run("LD-14_the_cleanup_after_a_merge_prunes_the_mirror_of_"+want, func(t *testing.T) {
			git, wired := &recordedGit{}, r.fg.trees.(hostGit)
			c := hostCleaner{git: hostGit{local: git, live: wired.live, delivery: wired.delivery}, forge: thForge{}, rm: noRelease{}}
			if err := c.Cleanup(t.Context(), sched.OnTaskHost(r.p, r.tasks[id]), id, 7); err != nil {
				t.Fatal(err)
			}
			elsewhere := func(l string) bool { return !strings.Contains(l, "/"+config.DefaultMirrorDirPrefix+want+"/") }
			if len(git.argv) != 2 || slices.ContainsFunc(git.argv, elsewhere) {
				t.Errorf("git %q, want the prune and the ref's removal in the mirror of %s", git.argv, want)
			}
		})
	}
}

// TestStopCheckOfTwoTasks covers SCENARIOS LD-14: the stop check of a task on host B compares with origin's branch and
// names fanin_push, the one of a local task compares with its upstream and names git push.
func TestStopCheckOfTwoTasks(t *testing.T) {
	r := newTHRig(t)
	r.spy.ahead = "1"
	for _, tc := range []struct {
		task                   model.TaskID
		place, asked, says, no string
	}{
		{thTask2, thHostB, "origin/" + hgBranch + "..HEAD", "call " + faninmcp.ToolPush, "git push"},
		{thTask3, thHere, "@{u}..HEAD", "git push -u", faninmcp.ToolPush},
	} {
		t.Run("LD-14_the_task_on_"+tc.place, func(t *testing.T) {
			r.spy.took()
			r.spy.lines = nil
			task := r.tasks[tc.task]
			task.PR = 7
			g, err := guard.New(guard.Deps{Config: r.sd.Config, Runs: thRuns{task}, Verify: thVerify{}, Runner: r.fg.treeRunner(),
				OnHost: sched.OnTaskHost, Tree: sched.WorktreeOf(r.st), Log: slog.New(slog.DiscardHandler)})
			if err != nil {
				t.Fatal(err)
			}
			why, err := g.Stop(t.Context(), "r1", "tok")
			if err != nil || !strings.Contains(why, tc.says) || strings.Contains(why, tc.no) {
				t.Errorf("Stop = %q %v, want %q and no %q", why, err, tc.says, tc.no)
			}
			if !strings.Contains(strings.Join(r.spy.lines, "\n"), tc.asked) {
				t.Errorf("git calls %q, want one that counts %s", r.spy.lines, tc.asked)
			}
			if got := r.spy.took(); !slices.Contains(got, tc.place) || slices.Contains(got, thHostA) {
				t.Errorf("called %v, want %s and never %s", got, tc.place, thHostA)
			}
		})
	}
}

// recordedGit records each command line.
type recordedGit struct{ argv []string }

func (g *recordedGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	g.argv = append(g.argv, strings.Join(cmd.Argv, " "))
	return runtime.Result{}, nil
}

// noRelease has no resource to release.
type noRelease struct{}

func (noRelease) ReleaseTask(context.Context, config.Project, model.TaskID) error { return nil }

// TestHomeStaysTheProjectsHost covers SCENARIOS LD-14: what fanind reads for itself stays on the project's first
// host, wherever the task runs, while the task's own mirror follows the task.
func TestHomeStaysTheProjectsHost(t *testing.T) {
	r := newTHRig(t)
	want, err := r.fg.control(r.p)
	if err != nil || !strings.Contains(want.Path, thHostA) {
		t.Fatalf("control = %q, %v; want the mirror of %s", want.Path, err, thHostA)
	}
	for id, task := range r.tasks {
		p := sched.OnTaskHost(r.p, task)
		if got, err := r.fg.control(p); err != nil || got.Path != want.Path || got.Host != config.HostLocal {
			t.Errorf("LD-14: control of %s = %s on %s, %v; want %s here", id, got.Path, got.Host, err, want.Path)
		}
		if got, err := r.fg.originDir(p); err != nil || got != want.Path {
			t.Errorf("LD-14: origin of %s = %q, %v; want %q", id, got, err, want.Path)
		}
	}
	if got := r.fg.mirrorDir(sched.OnTaskHost(r.p, r.tasks[thTask2])); !strings.Contains(got, thHostB) {
		t.Errorf("LD-14: mirror of the task on %s = %q", thHostB, got)
	}
}

// TestPathOfAProjectWithAWorkerHostNamesNoHost covers SCENARIOS LD-14: a path no task owns runs nowhere also in a
// project whose home is this host, once its list names a worker host.
func TestPathOfAProjectWithAWorkerHostNamesNoHost(t *testing.T) {
	noOwner := func(context.Context, string) (config.Project, bool, error) { return config.Project{}, false, nil }
	for name, tc := range map[string]struct {
		hosts []string
		want  error
	}{
		"local_first_with_a_worker_host": {[]string{config.HostLocal, thHostB}, sched.ErrTreeHost},
		"local_only":                     {[]string{config.HostLocal}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := config.Config{Projects: []config.Project{{Name: thProject, Path: hgClone, WorktreeDir: thTrees,
				Host: config.HostLocal, Hosts: tc.hosts, Loop: config.LoopFanin}}}
			for _, dir := range []string{hgClone, cfg.Projects[0].TreeRoot() + "9-gone"} {
				if _, ok, err := hostAt(t.Context(), cfg, noOwner, dir); ok || !errors.Is(err, tc.want) {
					t.Errorf("LD-14: host of %s = %t, %v; want no owner and %v", dir, ok, err, tc.want)
				}
			}
		})
	}
}
