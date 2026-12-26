package sched

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/worktree"
)

const (
	farTrees  = "/srv/trees"
	farBranch = "feat/x"
	// lostHost is the last_error of a resource on a host that is not up, as `fanin sweep` prints it.
	lostHost = "unreachable"
)

// reapHost is hostFar's recorded runner: a clone that lists every worktree below farTrees, clean and pushed unless
// answer says otherwise.
type reapHost struct {
	calls  []string
	answer func(line string) (string, error, bool)
}

func (h *reapHost) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	h.calls = append(h.calls, line)
	if h.answer != nil {
		if out, err, ok := h.answer(line); ok {
			return runtime.Result{Stdout: []byte(out)}, err
		}
	}
	return runtime.Result{}, nil
}

func (h *reapHost) WriteFile(context.Context, string, []byte, uint32) error { return nil }

func (h *reapHost) ReadFile(context.Context, string) ([]byte, bool, error) { return nil, false, nil }

// took returns the calls since the last took.
func (h *reapHost) took() []string {
	out := h.calls
	h.calls = nil
	return out
}

// removals are the calls that delete something.
func removals(calls []string) []string {
	return slices.DeleteFunc(slices.Clone(calls), func(c string) bool {
		return !strings.HasPrefix(c, "rm ") && !strings.Contains(c, "worktree remove") && !strings.Contains(c, "branch -D")
	})
}

// answers gives out and err for each call that holds part.
func answers(part, out string, err error) func(string) (string, error, bool) {
	return func(line string) (string, error, bool) { return out, err, strings.Contains(line, part) }
}

// reapRig runs reaper passes over a real store and worktree maker with hostFar's runner recorded. here records what
// ran on this host.
type reapRig struct {
	t      *testing.T
	s      *Scheduler
	st     *store.Store
	clk    *clock.Manual
	host   *reapHost
	here   *reapHost
	health *fakeHosts
	rt     *fakeRuntime
	files  Files
}

func newReapRig(t *testing.T) *reapRig {
	t.Helper()
	clk := clock.NewManual(epoch)
	r := &reapRig{t: t, clk: clk, st: storetest.Open(t, clk), host: &reapHost{}, here: &reapHost{},
		health: &fakeHosts{states: map[string]model.HostState{hostFar: model.HostUp}}, rt: newFakeRuntime()}
	r.files = Files{Dir: t.TempDir(), Remotes: map[string]RemoteHost{hostFar: {FS: r.host, Workdir: testWorkdir}}}
	trees := worktree.NewHosted(r.here, func(name string) (runtime.Runner, error) {
		if name != hostFar {
			return nil, fmt.Errorf("no runner for host %q", name)
		}
		return r.host, nil
	})
	r.s = &Scheduler{reaper: newReaperState(), closing: map[model.RunID]bool{}, done: make(chan func(context.Context)), d: Deps{Store: r.st, Clock: clk, Log: slog.New(slog.DiscardHandler), Files: r.files, Runtime: r.rt,
		Worktrees: trees, Hosts: r.health},
		projects: []config.Project{{Name: projAlpha, Path: thisClone, Loop: config.LoopFanin, Host: hostNext, Hosts: []string{hostNext, hostFar}}}}
	return r
}

// task adds an ended task kept on host with one canceled run id that ran there.
func (r *reapRig) task(id model.TaskID, host string, run model.RunID) {
	r.t.Helper()
	if err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "t", Prompt: "p", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.PlaceTask(ctx, id, host); err != nil {
			return err
		}
		w := model.Worker{Agent: string(id), Pane: "pane-" + string(id)}
		if host != config.HostLocal {
			w.Host = host
		}
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Worker: w}); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, id, model.TaskCanceled, "x")
	}); err != nil {
		r.t.Fatal(err)
	}
	if err := os.MkdirAll(r.files.RunDir(run), dirPerm); err != nil {
		r.t.Fatal(err)
	}
}

func (r *reapRig) register(kind model.ResourceKind, locator string, task model.TaskID, run model.RunID) {
	r.t.Helper()
	if err := r.st.RegisterResource(r.t.Context(), model.Resource{Kind: kind, Locator: locator, Project: projAlpha,
		TaskID: task, RunID: run}); err != nil {
		r.t.Fatal(err)
	}
}

// ended adds a canceled task on host with all its resources and returns its worktree.
func (r *reapRig) ended(id model.TaskID, host string) string {
	r.t.Helper()
	run := RunID(id, 1)
	r.task(id, host, run)
	tree := farTrees + "/" + string(id)
	r.register(model.ResourceRunDir, r.files.RunDir(run), id, run)
	r.register(model.ResourceWorktree, tree, id, run)
	r.register(model.ResourceLocalBranch, BranchLocator(thisClone, farBranch+string(id)), id, run)
	r.register(model.ResourcePane, string(id), id, run)
	return tree
}

// open lists the open resources of task id by kind.
func (r *reapRig) open(id model.TaskID) map[model.ResourceKind]model.Resource {
	r.t.Helper()
	rs, err := r.st.OpenResources(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[model.ResourceKind]model.Resource{}
	for _, res := range rs {
		if res.TaskID == id {
			out[res.Kind] = res
		}
	}
	return out
}

// kept counts the resource_kept events of task id.
func (r *reapRig) kept(id model.TaskID) int {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventResourceKept {
			n++
		}
	}
	return n
}

func (r *reapRig) pass() {
	r.t.Helper()
	r.s.reap(r.t.Context())
	r.s.reaped(r.t.Context())
}

// reaped plays the loop until the pass in flight ended.
func (s *Scheduler) reaped(ctx context.Context) {
	for s.reaper.busy {
		(<-s.done)(ctx)
	}
}

// bareSweeper is a scheduler of p without a loop, for a sweep of h's worktree_dir.
func (h *harness) bareSweeper(p config.Project) *Scheduler {
	return &Scheduler{d: Deps{Worktrees: h.wt, Store: h.st, Log: slog.New(slog.DiscardHandler), Clock: h.clk},
		reaper: newReaperState(), done: make(chan func(context.Context)), projects: []config.Project{p}}
}

// sweep runs one pass of s.
func (s *Scheduler) sweep(ctx context.Context) {
	s.reap(ctx)
	s.reaped(ctx)
}

// listTree makes the host's git list tree.
func listTree(tree string) func(string) (string, error, bool) {
	return answers("worktree list", "worktree "+tree+"\n", nil)
}

// both answers with the first of fns that knows the call.
func both(fns ...func(string) (string, error, bool)) func(string) (string, error, bool) {
	return func(line string) (string, error, bool) {
		for _, fn := range fns {
			if out, err, ok := fn(line); ok {
				return out, err, true
			}
		}
		return "", nil, false
	}
}

func rmRunDir(run model.RunID) string { return "rm -rf -- " + testWorkdir + "/runs/" + string(run) }

// TestRH26KeepsWhatIsNotSafeToRemove covers SCENARIOS RH-26: the refusals of a local removal hold on a remote host.
func TestRH26KeepsWhatIsNotSafeToRemove(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(string) (string, error, bool)
		want   string
		events int
	}{
		"RH-26_a_dirty_worktree":  {answers("status --porcelain", " M a.go\n", nil), model.ResourceDirty, 1},
		"RH-26_unpushed_commits":  {answers("rev-list", "abc\n", nil), "has commits no remote branch has", 0},
		"RH-26_an_unread_status":  {answers("status --porcelain", "", &runtime.ExitError{Code: 128}), "128", 0},
		"RH-26_an_unread_pushed":  {answers("rev-list", "", &runtime.ExitError{Code: 128}), "128", 0},
		"RH-26_a_lost_connection": {answers("rev-list", "", sshexec.ErrHostUnreachable), lostHost, 0},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReapRig(t)
			tree := r.ended("a1", hostFar)
			// git refuses to delete the branch of a worktree that stays.
			checkedOut := answers("branch -D", "", &runtime.ExitError{Code: 1})
			r.host.answer = both(listTree(tree), tc.answer, checkedOut)
			r.pass()
			r.pass()
			calls := r.host.took()
			if len(calls) == 0 {
				t.Fatal("the reaper asked the host nothing")
			}
			if got := slices.DeleteFunc(removals(calls), func(c string) bool { return strings.Contains(c, "branch -D") }); len(got) != 0 {
				t.Errorf("removed %q, want nothing", got)
			}
			open := r.open("a1")
			got := open[model.ResourceWorktree]
			if got.ID == 0 || !strings.Contains(got.LastError, tc.want) || (tc.want == lostHost && got.LastError != lostHost) {
				t.Errorf("worktree row = %+v, want it open with %q", got, tc.want)
			}
			if open[model.ResourceLocalBranch].ID == 0 {
				t.Error("the branch row is released, want it open")
			}
			if got := r.kept("a1"); got != tc.events {
				t.Errorf("resource_kept events = %d, want %d", got, tc.events)
			}
			if got := r.here.took(); len(got) != 0 {
				t.Errorf("ran here: %q, want nothing", got)
			}
		})
	}
}

// TestRH26AFailedRunDirRemovalIsTriedAgain covers SCENARIOS RH-26: a removal that stops half way keeps the row and the
// copy here.
func TestRH26AFailedRunDirRemovalIsTriedAgain(t *testing.T) {
	run := RunID("a1", 1)
	for name, answer := range map[string]func(string) (string, error, bool){
		"RH-26_rm_fails_half_way":        answers("rm -rf", "", &runtime.ExitError{Code: 1}),
		"RH-26_the_directory_stays":      answers("test ! -e", "", &runtime.ExitError{Code: 1}),
		"RH-26_the_check_cannot_be_read": answers("test ! -e", "", sshexec.ErrHostUnreachable),
	} {
		t.Run(name, func(t *testing.T) {
			r := newReapRig(t)
			r.task("a1", hostFar, run)
			r.register(model.ResourceRunDir, r.files.RunDir(run), "a1", run)
			r.clk.Advance(RunDirRetain)
			r.host.answer = answer
			r.pass()
			if got := r.open("a1")[model.ResourceRunDir]; got.ID == 0 || got.LastError == "" {
				t.Errorf("run_dir row = %+v, want it open with its error", got)
			}
			if _, err := os.Stat(r.files.RunDir(run)); err != nil {
				t.Errorf("copy here: %v, want it kept until the host's is gone", err)
			}
			if got := r.kept("a1"); got != 0 {
				t.Errorf("resource_kept events = %d, want none", got)
			}
			r.host.answer = nil
			r.host.took()
			r.clk.Advance(ReconcileEvery)
			r.pass()
			if diff := cmp.Diff([]string{rmRunDir(run)}, removals(r.host.took())); diff != "" {
				t.Errorf("removed on the next pass (-want +got):\n%s", diff)
			}
			if got := r.open("a1"); len(got) != 0 {
				t.Errorf("open after the next pass = %v, want none", kindsOf(got))
			}
		})
	}
}

// TestRH26RefusesAPathOutsideTheRuns covers SCENARIOS RH-26: only a direct child of <workdir>/runs is ever deleted.
func TestRH26RefusesAPathOutsideTheRuns(t *testing.T) {
	refused := func(t *testing.T, r *reapRig, local string) {
		t.Helper()
		r.clk.Advance(RunDirRetain)
		r.pass()
		if got := r.host.took(); len(got) != 0 {
			t.Errorf("ran on the host: %q, want nothing", got)
		}
		if got := r.open("a1")[model.ResourceRunDir]; got.ID == 0 || !strings.Contains(got.LastError, "run") {
			t.Errorf("run_dir row = %+v, want it open with the refusal", got)
		}
		if _, err := os.Stat(local); err != nil {
			t.Errorf("directory here: %v, want it kept", err)
		}
	}
	for _, id := range []model.RunID{".", "..", "../runs", "../../etc", "a/../b", "x/y", "x/", "/etc"} {
		t.Run("RH-26_run_id_"+strings.ReplaceAll(string(id), "/", "_"), func(t *testing.T) {
			r := newReapRig(t)
			local := t.TempDir()
			r.files.Dir = filepath.Join(local, "a", "b", "c")
			r.task("a1", hostFar, id)
			r.register(model.ResourceRunDir, local, "a1", id)
			refused(t, r, local)
		})
	}
	t.Run("RH-26_an_empty_run_id", func(t *testing.T) {
		r := newReapRig(t)
		r.task("a1", hostFar, RunID("a1", 1))
		local := t.TempDir()
		r.register(model.ResourceRunDir, local, "a1", "")
		refused(t, r, local)
	})
	for name, workdir := range map[string]string{"empty": "", "relative": "srv/fanin"} {
		t.Run("RH-26_a_workdir_that_is_"+name, func(t *testing.T) {
			r := newReapRig(t)
			run := RunID("a1", 1)
			r.files.Remotes[hostFar] = RemoteHost{FS: r.host, Workdir: workdir}
			r.task("a1", hostFar, run)
			r.register(model.ResourceRunDir, r.files.RunDir(run), "a1", run)
			refused(t, r, r.files.RunDir(run))
		})
	}
}

// TestRH26TheRemovalItselfRefuses covers SCENARIOS RH-26 for a caller that names no run or a host without an entry.
func TestRH26TheRemovalItselfRefuses(t *testing.T) {
	host := &reapHost{}
	f := Files{Remotes: map[string]RemoteHost{hostFar: {FS: host, Workdir: testWorkdir}}}
	if err := f.RemoveRemoteRunDir(t.Context(), config.Project{Name: projAlpha, Host: hostFar}, ""); !errors.Is(err, ErrRunDirPath) {
		t.Errorf("RH-26: empty run id = %v, want ErrRunDirPath", err)
	}
	if err := f.RemoveRemoteRunDir(t.Context(), config.Project{Name: projAlpha, Host: hostLost}, "r1"); !errors.Is(err, ErrNoRemoteHost) {
		t.Errorf("RH-26: unknown host = %v, want ErrNoRemoteHost", err)
	}
	if got := host.took(); len(got) != 0 {
		t.Errorf("RH-26: ran %q, want nothing", got)
	}
}

// TestRH26ARunWithoutAStoredHost covers SCENARIOS RH-26: a run written before runs.host was kept from its creation goes
// with the task's host.
func TestRH26ARunWithoutAStoredHost(t *testing.T) {
	for host, want := range map[string]string{hostFar: hostFar, "": config.HostLocal} {
		rt := reapTask{task: model.Task{ID: "a1", Host: host}, runs: map[model.RunID]model.Run{"r1": {ID: "r1"}}}
		got, err := resourceHost(config.Project{Host: hostNext}, model.Resource{Kind: model.ResourceRunDir, RunID: "r1"}, rt)
		if err != nil || got != want {
			t.Errorf("RH-26: host of a run of a task on %q = %q, %v; want %q", host, got, err, want)
		}
	}
}

// TestRH27TheTempDirectoryWaitsForTheHost covers SCENARIOS RH-27: a run's temp directory on a down host stays tracked.
func TestRH27TheTempDirectoryWaitsForTheHost(t *testing.T) {
	r := newReapRig(t)
	r.s.temp.open = map[tempDir]bool{{host: hostFar, run: RunID("a1", 1)}: true}
	r.health.states = map[string]model.HostState{hostFar: model.HostUnreachable}
	r.s.removeEndedTemp(t.Context())
	if r.s.temp.busy || len(r.s.temp.open) != 1 {
		t.Errorf("busy %t, tracked %v; want nothing started and the directory still tracked", r.s.temp.busy, r.s.temp.open)
	}
}

// TestRH27NothingIsReapedWhileTheHostIsDown covers SCENARIOS RH-27.
func TestRH27NothingIsReapedWhileTheHostIsDown(t *testing.T) {
	for _, state := range []model.HostState{model.HostUnreachable, model.HostTunnelDown, model.HostVersionMismatch, ""} {
		t.Run("RH-27_a_host_that_is_"+string(state), func(t *testing.T) {
			r := newReapRig(t)
			tree := r.ended("a1", hostFar)
			r.host.answer = listTree(tree)
			r.clk.Advance(RunDirRetain)
			r.health.states = map[string]model.HostState{hostFar: state}
			if state == "" {
				r.health.states = map[string]model.HostState{}
			}
			r.pass()
			r.pass()
			if got := r.host.took(); len(got) != 0 {
				t.Errorf("ran on the host: %q, want nothing", got)
			}
			if got := r.rt.stops(); len(got) != 0 {
				t.Errorf("stopped %q, want no terminal", got)
			}
			open := r.open("a1")
			if len(open) != 4 || r.kept("a1") != 0 {
				t.Errorf("open = %v with %d resource_kept events, want all four and none", kindsOf(open), r.kept("a1"))
			}
			for kind, res := range open {
				if res.LastError != lostHost {
					t.Errorf("%s last error = %q, want %q", kind, res.LastError, lostHost)
				}
			}
			r.health.states = map[string]model.HostState{hostFar: model.HostUp}
			r.pass()
			if got := r.open("a1"); len(got) != 0 {
				t.Errorf("open after the first pass with the host up = %v, want none", kindsOf(got))
			}
			if got := removals(r.host.took()); !slices.Contains(got, rmRunDir(RunID("a1", 1))) {
				t.Errorf("removed %q, want the run directory among them", got)
			}
		})
	}
}

// TestRH27ADownHostTakesNoTry covers SCENARIOS RH-27: the budget of a pass is spent on hosts that answer.
func TestRH27ADownHostTakesNoTry(t *testing.T) {
	setup := func(t *testing.T) *reapRig {
		r := newReapRig(t)
		for i := range ReapPerPass + 1 {
			r.ended(model.TaskID(fmt.Sprintf("a%d", i+1)), hostFar)
		}
		r.ended("b1", config.HostLocal)
		return r
	}
	t.Run("RH-27_a_backlog_on_a_down_host_leaves_the_budget_to_this_one", func(t *testing.T) {
		r := setup(t)
		r.health.states = map[string]model.HostState{hostFar: model.HostUnreachable}
		r.pass()
		if diff := cmp.Diff([]model.ResourceKind{model.ResourceRunDir}, kindsOf(r.open("b1"))); diff != "" {
			t.Errorf("open of the local task (-want +got):\n%s", diff)
		}
		if got := r.open(model.TaskID(fmt.Sprintf("a%d", ReapPerPass+1)))[model.ResourceWorktree].LastError; got != lostHost {
			t.Errorf("last error beyond the budget = %q, want %q", got, lostHost)
		}
	})
	t.Run("RH-27_a_host_lost_within_the_pass_is_asked_once", func(t *testing.T) {
		r := setup(t)
		r.host.answer = func(string) (string, error, bool) { return "", sshexec.ErrHostUnreachable, true }
		r.s.d.Runtime = nil
		for i := range ReapPerPass + 1 {
			if err := r.st.ReleaseResourceAt(t.Context(), model.ResourcePane, fmt.Sprintf("a%d", i+1)); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.st.ReleaseResourceAt(t.Context(), model.ResourcePane, "b1"); err != nil {
			t.Fatal(err)
		}
		r.pass()
		if got := r.host.took(); len(got) != 1 {
			t.Errorf("calls to the lost host = %q, want one", got)
		}
		if diff := cmp.Diff([]model.ResourceKind{model.ResourceRunDir}, kindsOf(r.open("b1"))); diff != "" {
			t.Errorf("open of the local task (-want +got):\n%s", diff)
		}
		if got := r.open("a1")[model.ResourceLocalBranch].LastError; got != lostHost || r.kept("a1") != 0 {
			t.Errorf("branch last error = %q with %d events, want %q and none", got, r.kept("a1"), lostHost)
		}
	})
}

// TestRH27AnOutageRepeatsNoReport covers SCENARIOS RH-27: a tree reported dirty before an outage is not reported again.
func TestRH27AnOutageRepeatsNoReport(t *testing.T) {
	r := newReapRig(t)
	tree := r.ended("a1", hostFar)
	r.host.answer = both(listTree(tree), answers("status --porcelain", " M a.go\n", nil))
	r.pass()
	for range 3 {
		r.health.states = map[string]model.HostState{hostFar: model.HostUnreachable}
		r.pass()
		if got := r.open("a1")[model.ResourceWorktree].LastError; got != lostHost {
			t.Errorf("last error while down = %q, want %q", got, lostHost)
		}
		r.health.states = map[string]model.HostState{hostFar: model.HostUp}
		r.pass()
	}
	if got := r.open("a1")[model.ResourceWorktree].LastError; got != model.ResourceDirty || r.kept("a1") != 1 {
		t.Errorf("last error = %q with %d resource_kept events, want %q and one", got, r.kept("a1"), model.ResourceDirty)
	}
}

// TestRH27AConnectionLostWhileDeletingIsNoLeftover covers SCENARIOS RH-27.
func TestRH27AConnectionLostWhileDeletingIsNoLeftover(t *testing.T) {
	r := newReapRig(t)
	r.ended("a1", hostFar)
	r.host.answer = answers("rm -rf", "", sshexec.ErrHostUnreachable)
	r.pass()
	if got := r.open("a1")[model.ResourceWorktree].LastError; got != lostHost || r.kept("a1") != 0 {
		t.Errorf("last error = %q with %d resource_kept events, want %q and none", got, r.kept("a1"), lostHost)
	}
}

// TestRH27AReviewWorktreeIsOnThisHost covers SCENARIOS RH-27: a review ran on the control host, whatever host is down.
func TestRH27AReviewWorktreeIsOnThisHost(t *testing.T) {
	r := newReapRig(t)
	wt := &fakeWorktrees{}
	r.s.d.Worktrees = wt
	r.health.states = map[string]model.HostState{hostFar: model.HostUnreachable}
	r.task("a1", hostFar, RunID("a1", 1))
	r.register(model.ResourceReviewWorktree, "/srv/review-1", "a1", RunID("a1", 1))
	r.pass()
	if diff := cmp.Diff([]string{"/srv/review-1"}, wt.removedAll()); diff != "" {
		t.Errorf("removed (-want +got):\n%s", diff)
	}
}

// TestRH26RemovesOnTheRunsHost covers SCENARIOS RH-26: every kind goes on the host the task and its run were on.
func TestRH26RemovesOnTheRunsHost(t *testing.T) {
	parallel(t)
	run := RunID("a1", 1)
	t.Run("RH-26_all_four_kinds", func(t *testing.T) {
		r := newReapRig(t)
		tree := r.ended("a1", hostFar)
		r.host.answer = listTree(tree)
		r.pass()
		clone := "git -C " + thisClone
		if diff := cmp.Diff([]string{clone + " worktree remove " + tree, "rm -rf -- " + tree, clone + " branch -D " + farBranch + "a1"},
			removals(r.host.took())); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"a1"}, r.rt.stops()); diff != "" {
			t.Errorf("stopped (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]model.ResourceKind{model.ResourceRunDir}, kindsOf(r.open("a1"))); diff != "" {
			t.Errorf("open (-want +got):\n%s", diff)
		}
		// The task let go of its host with its trees; the run directory is still on the run's.
		r.clk.Advance(RunDirRetain)
		r.pass()
		if diff := cmp.Diff([]string{rmRunDir(run), "test ! -e " + testWorkdir + "/runs/" + string(run)}, r.host.took()); diff != "" {
			t.Errorf("run on the host (-want +got):\n%s", diff)
		}
		if _, err := os.Stat(r.files.RunDir(run)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("copy here: %v, want it gone", err)
		}
		if got := r.open("a1"); len(got) != 0 {
			t.Errorf("open = %v, want none", kindsOf(got))
		}
		if got := r.here.took(); len(got) != 0 {
			t.Errorf("ran here: %q, want nothing", got)
		}
	})
	t.Run("RH-26_a_local_run_is_removed_here_only", func(t *testing.T) {
		r := newReapRig(t)
		r.ended("a1", config.HostLocal)
		r.clk.Advance(RunDirRetain)
		r.pass()
		if got := r.open("a1"); len(got) != 0 {
			t.Errorf("open = %v, want none", kindsOf(got))
		}
		if _, err := os.Stat(r.files.RunDir(run)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("run directory: %v, want it gone", err)
		}
		if got := r.host.took(); len(got) != 0 {
			t.Errorf("ran on %s: %q, want nothing", hostFar, got)
		}
	})
	t.Run("RH-26_a_run_whose_worker_never_started_names_its_host", func(t *testing.T) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.wt.err = errWorktree
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.run(run).Worker; got.Host != hostFar || got.Pane != "" {
			t.Errorf("worker = %+v, want no pane and host %s", got, hostFar)
		}
	})
	t.Run("RH-26_a_follow_up_run_whose_worker_never_started_names_its_host", func(t *testing.T) {
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.start()
		first, next := h.startOwner("a1"), RunID("a1", 2)
		h.rt.mu.Lock()
		h.rt.startErr = errPaneGone
		h.rt.mu.Unlock()
		h.spend(first.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(func() bool { return len(h.runs("a1")) == 2 && h.run(next).State == model.RunFailed })
		if got := h.run(next).Worker; got.Host != hostFar || got.Pane != "" {
			t.Errorf("worker of run 2 = %+v, want no pane and host %s", got, hostFar)
		}
	})
}

// TestRH27TheRunEndReaperWaitsForTheHost covers SCENARIOS RH-27: a live worker of an ended task is closed once its host is up.
func TestRH27TheRunEndReaperWaitsForTheHost(t *testing.T) {
	r := newReapRig(t)
	run := RunID("a1", 1)
	r.task("a1", hostFar, run)
	reap := func() {
		t.Helper()
		if err := r.s.reapWorker(t.Context(), run, false); err != nil {
			t.Fatal(err)
		}
	}
	r.health.states = map[string]model.HostState{hostFar: model.HostUnreachable}
	r.s.closing = map[model.RunID]bool{}
	reap()
	if len(r.s.closing) != 0 {
		t.Errorf("closing = %v while the host is down, want none", r.s.closing)
	}
	r.health.states = map[string]model.HostState{hostFar: model.HostUp}
	r.s.done = make(chan func(context.Context), 1)
	reap()
	if !r.s.closing[run] {
		t.Error("the worker is not closed with the host up")
	}
	<-r.s.done
}
