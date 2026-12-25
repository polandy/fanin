package sched

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// hostNext is the host alpha's config names after a restart; nobody probes it, so it is unreachable.
const hostNext = "next"

// nextDown is the wait of a task that has not started on alpha's new host.
const nextDown = "host " + hostNext + " unreachable"

// thisClone is alpha's clone, at the same path on every host; hostLost is in no config.
const (
	thisClone = "/srv/clones/alpha"
	hostLost  = "host-lost"
)

// moveConfig restarts fanind with alpha on hostNext in its config; hostFar stays a configured, healthy host.
func (h *harness) moveConfig() {
	h.t.Helper()
	h.cfg.Hosts[hostNext] = config.Host{Name: hostNext, Address: "w@example.org"}
	h.remoteHosts[hostNext] = true
	projects := slices.Clone(h.cfg.Projects)
	projects[0].Host = hostNext
	h.cfg.Projects = projects
	h.restart()
}

// requeue ends run and queues its task again.
func (h *harness) requeue(run model.Run) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunFailed, "again"); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, run.TaskID, model.TaskQueued, "again")
	})
}

// notOn lists what was touched on another host than host.
func (h *harness) notOn(host string) []string {
	h.t.Helper()
	return slices.DeleteFunc(h.wt.touched(), func(s string) bool { return strings.HasSuffix(s, " on "+host) })
}

// TestFirstRunStoresTheHost covers SCENARIOS LD-14.
func TestFirstRunStoresTheHost(t *testing.T) {
	parallel(t)
	t.Run("LD-14_the_first_run_stores_the_projects_host_on_the_task_and_the_run", func(t *testing.T) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.start()
		run := h.startOwner("a1")
		if got := h.task("a1").Host; got != hostFar || run.Worker.Host != hostFar {
			t.Errorf("task host %q run host %q, want %q on both", got, run.Worker.Host, hostFar)
		}
	})
	t.Run("LD-14_a_local_task_names_its_host_too", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		if got := h.task("a1").Host; got != config.HostLocal || run.Worker.Host != "" {
			t.Errorf("task host %q run host %q, want %q and none, as before", got, run.Worker.Host, config.HostLocal)
		}
	})
}

// TestKeptHost covers SCENARIOS LD-14: every later run stays where the worktree is, whatever the config says.
func TestKeptHost(t *testing.T) {
	parallel(t)
	t.Run("LD-14_a_handover_after_a_config_change_stays_on_the_kept_host", func(t *testing.T) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.start()
		run := h.startOwner("a1")
		h.moveConfig()
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.startSpec(AgentName("a1", 2)).Host; got != hostFar || h.task("a1").Host != hostFar {
			t.Errorf("second run on %q, task on %q; want %q", got, h.task("a1").Host, hostFar)
		}
		if got := h.run(RunID("a1", 2)).Worker.Host; got != hostFar {
			t.Errorf("run host = %q, want %q", got, hostFar)
		}
		if got := h.notOn(hostFar); len(got) != 0 {
			t.Errorf("touched %v, want nothing off %s", got, hostFar)
		}
	})
	t.Run("LD-14_a_resume_starts_on_the_kept_host_while_a_new_task_waits_for_the_new_one", func(t *testing.T) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.start()
		run := h.startOwner("a1")
		h.moveConfig()
		h.addTask(ownerTask("a2"))
		h.requeue(run)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.quiet()
		if got := h.startSpec(AgentName("a1", 2)).Host; got != hostFar {
			t.Errorf("second run on %q, want %q", got, hostFar)
		}
		if diff := cmp.Diff([]string{nextDown}, h.hostWaits("a2")); diff != "" {
			t.Errorf("waits of a2 (-want +got):\n%s", diff)
		}
		if got := h.task("a2"); got.Host != "" || len(h.runs("a2")) != 0 {
			t.Errorf("a2 host %q with %d runs, want none", got.Host, len(h.runs("a2")))
		}
	})
	t.Run("LD-14_a_kept_host_that_is_down_holds_the_task_while_others_start", func(t *testing.T) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.start()
		run := h.startOwner("a1")
		h.stop()
		h.cfg.Projects = slices.Clone(h.cfg.Projects)
		h.cfg.Projects[0].Host = config.HostLocal
		h.far, h.files = nil, Files{Dir: t.TempDir(), DaemonURL: testDaemonURL}
		h.restart()
		h.requeue(run)
		h.startOwner("a2")
		h.quiet()
		if diff := cmp.Diff([]string{"host " + hostFar + " unreachable"}, h.hostWaits("a1")); diff != "" {
			t.Errorf("waits of a1 (-want +got):\n%s", diff)
		}
		if a1, a2 := h.task("a1").Host, h.task("a2").Host; a1 != hostFar || a2 != config.HostLocal || len(h.runs("a1")) != 1 {
			t.Errorf("a1 on %q with %d runs, a2 on %q; want a1 held on %s and a2 local", a1, len(h.runs("a1")), a2, hostFar)
		}
	})
	t.Run("LD-14_a_kept_host_no_longer_configured_holds_the_task", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a1"))
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.PlaceTask(ctx, "a1", hostLost) })
		h.withOwner()
		h.start()
		h.startOwner("a2")
		h.quiet()
		if diff := cmp.Diff([]string{"host " + hostLost + " is not configured"}, h.hostWaits("a1")); diff != "" {
			t.Errorf("waits of a1 (-want +got):\n%s", diff)
		}
		if got := h.task("a1"); got.Host != hostLost || got.State != model.TaskQueued || len(h.runs("a1")) != 0 {
			t.Errorf("a1 = %s on %q with %d runs, want queued on gone without one", got.State, got.Host, len(h.runs("a1")))
		}
	})
}

// TestHostReleased covers SCENARIOS LD-14: the reaper removes on the kept host and lets go of it.
func TestHostReleased(t *testing.T) {
	parallel(t)
	setup := func(t *testing.T) (*harness, model.Run) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.start()
		run := h.startOwner("a1")
		h.moveConfig()
		return h, run
	}
	t.Run("LD-14_the_reapers_removal_releases_the_host", func(t *testing.T) {
		h, run := setup(t)
		h.cancelled(run)
		h.reapPass()
		h.until(func() bool { return len(h.wt.removedAll()) >= 2 })
		h.quiet()
		if got := h.task("a1").Host; got != "" {
			t.Errorf("host = %q after the removal, want none", got)
		}
		if got := h.notOn(hostFar); len(got) != 0 {
			t.Errorf("touched %v, want nothing off %s", got, hostFar)
		}
	})
	t.Run("LD-14_a_failed_removal_keeps_the_host", func(t *testing.T) {
		h, run := setup(t)
		h.wt.setRemoveErr(errWorktree)
		h.cancelled(run)
		h.reapPass()
		if got := h.task("a1").Host; got != hostFar {
			t.Errorf("host = %q, want %q kept", got, hostFar)
		}
		if _, open := h.openRes()[model.ResourceWorktree]; !open {
			t.Error("the worktree row is gone, want it open")
		}
	})
}

// TestContinuedBranchTakesTheHost covers SCENARIOS LD-14.
func TestContinuedBranchTakesTheHost(t *testing.T) {
	parallel(t)
	setup := func(t *testing.T) (*harness, model.Run) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.start()
		run := h.startOwner("a1")
		h.moveConfig()
		return h, h.run(run.ID)
	}
	cont := func(branch string) model.Task {
		task := ownerTask("a2")
		task.Branch = branch
		return task
	}
	failed := func(h *harness, run model.Run) {
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, run.ID, model.RunFailed, "x"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskFailed, "x")
		})
	}
	t.Run("LD-14_a_branch_whose_worktree_is_on_an_unlisted_host_takes_the_projects_host", func(t *testing.T) {
		h, run := setup(t)
		failed(h, run)
		h.addTask(cont(run.Branch))
		h.quiet()
		if diff := cmp.Diff([]string{nextDown}, h.hostWaits("a2")); diff != "" {
			t.Errorf("waits of a2 (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-14_a_branch_with_a_live_worktree_starts_on_its_host", func(t *testing.T) {
		h, run := setup(t)
		projects := slices.Clone(h.cfg.Projects)
		projects[0].Hosts = []string{hostNext, hostFar}
		h.cfg.Projects = projects
		h.restart()
		failed(h, run)
		h.addTask(cont(run.Branch))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if got := h.startSpec(AgentName("a2", 1)).Host; got != hostFar || h.task("a2").Host != hostFar {
			t.Errorf("a2 runs on %q and keeps %q, want %q", got, h.task("a2").Host, hostFar)
		}
	})
	t.Run("LD-14_a_branch_whose_worktree_is_gone_takes_the_projects_host", func(t *testing.T) {
		h, run := setup(t)
		h.cancelled(run)
		h.reapPass()
		h.until(func() bool { return h.task("a1").Host == "" })
		h.addTask(cont(run.Branch))
		h.quiet()
		if diff := cmp.Diff([]string{nextDown}, h.hostWaits("a2")); diff != "" {
			t.Errorf("waits of a2 (-want +got):\n%s", diff)
		}
	})
}

// TestSweepByTaskHost covers SCENARIOS LD-14: the sweep judges a local directory only by tasks that ran here.
func TestSweepByTaskHost(t *testing.T) {
	parallel(t)
	sweep := func(t *testing.T, projectHost string) []string {
		h, dir := sweepHarness(t, "alpha-a5-here", "alpha-a6-there", "alpha-a7-nowhere")
		for id, host := range map[model.TaskID]string{"a5": config.HostLocal, "a6": hostFar, "a7": ""} {
			h.addTask(model.Task{ID: id, State: model.TaskDone})
			if host != "" {
				h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.PlaceTask(ctx, id, host) })
			}
		}
		s := &Scheduler{d: Deps{Worktrees: h.wt, Store: h.st, Log: slog.New(slog.DiscardHandler)}}
		p := h.cfg.Projects[0]
		p.Host = projectHost
		s.projects = []config.Project{p}
		s.sweepTrees(t.Context())
		for i, o := range h.wt.on {
			h.wt.on[i] = strings.ReplaceAll(o, dir+string(os.PathSeparator), "")
		}
		return h.wt.on
	}
	t.Run("LD-14_a_remote_project_sweeps_the_trees_of_its_local_tasks", func(t *testing.T) {
		if diff := cmp.Diff([]string{"remove alpha-a5-here on local"}, sweep(t, hostFar)); diff != "" {
			t.Errorf("touched (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-14_a_local_project_leaves_the_path_of_a_remote_task_alone", func(t *testing.T) {
		if diff := cmp.Diff([]string{"remove alpha-a5-here on local", "remove alpha-a7-nowhere on local"},
			sweep(t, config.HostLocal)); diff != "" {
			t.Errorf("touched (-want +got):\n%s", diff)
		}
	})
}

// TestTreeOwnerHost covers SCENARIOS LD-14: the task that owns a worktree says on which host it is.
func TestTreeOwnerHost(t *testing.T) {
	st := storetest.Open(t, clock.NewManual(epoch))
	cfg := config.Config{Projects: []config.Project{{Name: projAlpha, Path: thisClone, Host: hostNext}}}
	err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		for id, project := range map[model.TaskID]string{"a1": projAlpha, "a2": projAlpha, "x1": "dropped"} {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: project, Title: "t", Prompt: "p", Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		return tx.PlaceTask(ctx, "a1", hostFar)
	})
	if err != nil {
		t.Fatal(err)
	}
	for id, tree := range map[model.TaskID]string{"a1": thisClone + "-1", "a2": thisClone + "-2", "x1": "/srv/dropped-1"} {
		registerRes(t, st, model.ResourceWorktree, tree, id)
	}
	owner := TreeOwnerOf(cfg, st)
	for tree, want := range map[string]string{thisClone + "-1": hostFar, thisClone + "-2/sub": hostNext, thisClone: ""} {
		p, ok, err := owner(t.Context(), tree)
		if err != nil || ok != (want != "") || p.Host != want {
			t.Errorf("LD-14: owner of %s = host %q %t %v, want %q", tree, p.Host, ok, err, want)
		}
	}
	if _, _, err := owner(t.Context(), "/srv/dropped-1"); !errors.Is(err, ErrTreeHost) {
		t.Errorf("LD-14: owner in a dropped project = %v, want ErrTreeHost", err)
	}
}

// hostRunner records the host a call was bound to.
type hostRunner struct {
	host string
	ran  *[]string
}

func (r hostRunner) On(p config.Project) runtime.Runner { return hostRunner{host: p.Host, ran: r.ran} }

func (r hostRunner) Run(context.Context, runtime.Cmd) (runtime.Result, error) {
	*r.ran = append(*r.ran, r.host)
	return runtime.Result{}, nil
}

// TestCloneCallsNameTheirHost covers SCENARIOS LD-14: a git call in the clone runs on the host its caller names.
func TestCloneCallsNameTheirHost(t *testing.T) {
	parallel(t)
	t.Run("LD-14_the_unpushed_scan_runs_on_the_tasks_host", func(t *testing.T) {
		var ran []string
		p := config.Project{Name: projAlpha, Path: thisClone, Host: hostFar}
		if _, err := (GitUnpushed{Runner: hostRunner{ran: &ran}}).Unpushed(t.Context(), p, "feat/x"); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{hostFar}, ran); diff != "" {
			t.Errorf("hosts (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-14_a_silent_stop_scans_the_kept_host", func(t *testing.T) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.start()
		run := h.startOwner("a1")
		h.moveConfig()
		h.push(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle})
		h.quiet()
		h.push(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle})
		h.until(func() bool { return len(h.up.asked()) > 0 })
		if diff := cmp.Diff([]string{hostFar}, h.up.hosts[:1]); diff != "" {
			t.Errorf("scanned hosts (-want +got):\n%s", diff)
		}
	})
}

// placedRuns is a run of task t1, which keeps host.
type placedRuns struct {
	fakePushRuns
	host string
}

func (r placedRuns) Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error) {
	run, task, err := r.fakePushRuns.Current(ctx, id, token)
	task.Host = r.host
	return run, task, err
}

// TestPushGoesToTheTasksHost covers SCENARIOS LD-14 for fanin_push.
func TestPushGoesToTheTasksHost(t *testing.T) {
	for _, tc := range []struct{ name, project, task string }{
		{"LD-14_a_task_kept_on_another_host", hostNext, hostFar},
		{"LD-14_a_remote_task_of_a_local_project", config.HostLocal, hostFar},
		{"LD-14_a_local_task_of_a_remote_project", hostFar, config.HostLocal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, asked := okDeliverer(), []string{}
			p, err := NewPusher(pusherDeps(t, PusherDeps{Runs: placedRuns{fakePushRuns{branch: pushRunBr}, tc.task},
				Config:    config.Config{Projects: []config.Project{{Name: pushProj, Base: pushBaseBr, Host: tc.project}}},
				Deliverer: d, HostHeads: func(host string) (PushHeads, error) {
					asked = append(asked, host)
					return &fakeHeads{branch: pushRunBr}, nil
				}}))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr}); err != nil {
				t.Fatal(err)
			}
			if len(d.got) != 1 || d.got[0].Project.Host != tc.task {
				t.Errorf("deliveries = %+v, want one on %s", d.got, tc.task)
			}
			if remote := tc.task != config.HostLocal; remote != (len(asked) > 0) || slices.ContainsFunc(asked, func(h string) bool { return h != tc.task }) {
				t.Errorf("worktree read on %v, want %s", asked, tc.task)
			}
		})
	}
}

// TestHeldBranchHolderIsOnTheSameHost covers SCENARIOS LD-14: the same path on another host is another worktree.
func TestHeldBranchHolderIsOnTheSameHost(t *testing.T) {
	h := newHarness(t, testConfig())
	h.start()
	h.startOwner("a1")
	path := h.wt.prepared()[0].Path
	for host, want := range map[string]model.TaskID{config.HostLocal: "a1", hostFar: ""} {
		p := h.alpha()
		p.Host = host
		var got model.Task
		var err error
		h.onLoop(func(ctx context.Context) { got, err = h.s.holderOf(ctx, p, "a2", filepath.Clean(path)) })
		if err != nil || got.ID != want {
			t.Errorf("LD-14: holder of %s on %s = %q %v, want %q", path, host, got.ID, err, want)
		}
	}
}

// TestTempHostsHoldTheKeptOnes covers SCENARIOS LD-14: the temp sweep visits a host a task still keeps.
func TestTempHostsHoldTheKeptOnes(t *testing.T) {
	st := storetest.Open(t, clock.NewManual(epoch))
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "t", Prompt: "p", Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.PlaceTask(ctx, "a1", hostFar)
	}); err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{d: Deps{Store: st, Log: slog.New(slog.DiscardHandler)}, projects: []config.Project{{Name: projAlpha}}}
	if diff := cmp.Diff([]string{hostFar, config.HostLocal}, s.tempHosts(t.Context())); diff != "" {
		t.Errorf("LD-14: hosts (-want +got):\n%s", diff)
	}
}
