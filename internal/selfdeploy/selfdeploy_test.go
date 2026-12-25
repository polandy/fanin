package selfdeploy_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/selfdeploy"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	proj       = "fanin"
	running    = "aaaa1111"
	newer      = "bbbb2222"
	command    = "systemd-run --user deploy-self.sh deploy"
	retryAfter = 20 * time.Minute
)

var (
	t0      = time.Date(2026, 12, 6, 1, 53, 0, 0, time.UTC)
	argv    = []string{"sh", "-c", command}
	errDisk = errors.New("disk full")
)

type fixture struct {
	st    *store.Store
	clk   *clock.Manual
	run   *testutil.RecordingRunner
	drain *drain.State
	dir   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clk := clock.NewManual(t0)
	return &fixture{st: storetest.Open(t, clk), clk: clk, run: testutil.NewRecordingRunner(t), drain: drain.New(),
		dir: t.TempDir()}
}

// deployer is fanind's deployer of the running commit, as a start builds it.
func (f *fixture) deployer(t *testing.T, commit string) *selfdeploy.Deployer {
	t.Helper()
	d, err := selfdeploy.New(selfdeploy.Deps{Project: proj, Command: command, RetryAfter: retryAfter, Store: f.st,
		Runner: f.run, Clock: f.clk, Running: commit, StateDir: f.dir, Drain: f.drain})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return d
}

func (f *fixture) do(t *testing.T, fn func(ctx context.Context, tx *store.Tx) error) {
	t.Helper()
	if err := f.st.Transition(t.Context(), fn); err != nil {
		t.Fatal(err)
	}
}

// task creates an open task of the self project in state.
func (f *fixture) task(t *testing.T, id string, state model.TaskState) {
	t.Helper()
	f.do(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: model.TaskID(id), Project: proj, Title: id, Shape: model.ShapePR,
			State: state})
	})
}

// merge records a merge of task id, which then sits in post-merge.
func (f *fixture) merge(t *testing.T, id string) {
	t.Helper()
	f.task(t, id, model.TaskPostMerge)
	f.do(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: proj, TaskID: model.TaskID(id),
			Detail: "merged"})
		return err
	})
}

// finish ends the post-merge step of task id.
func (f *fixture) finish(t *testing.T, id string) {
	t.Helper()
	f.do(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, model.TaskID(id), model.TaskDone, "post-merge done")
	})
}

func (f *fixture) tick(t *testing.T, d *selfdeploy.Deployer) {
	t.Helper()
	if err := d.Tick(t.Context()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
}

// deployEvents are the self-deploy events in log order.
func (f *fixture) deployEvents(t *testing.T) []model.Event {
	t.Helper()
	evs, err := f.st.EventsAfter(t.Context(), 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		switch ev.Type {
		case model.EventDeployWaiting, model.EventDeployStarted, model.EventDeployFailed, model.EventDeployed:
			out = append(out, ev)
		}
	}
	return out
}

// kinds renders each deploy event as type/reason.
func kinds(evs []model.Event) []string {
	var out []string
	for _, ev := range evs {
		out = append(out, string(ev.Type)+"/"+ev.Attrs[model.AttrReason])
	}
	return out
}

func wantKinds(t *testing.T, f *fixture, want ...string) []model.Event {
	t.Helper()
	evs := f.deployEvents(t)
	if diff := cmp.Diff(want, kinds(evs)); diff != "" {
		t.Fatalf("deploy events (-want +got):\n%s", diff)
	}
	return evs
}

// see SCENARIOS DP-8: the slow case of 2026-12-06: merges sat undeployed for hours because nothing triggered a deploy;
// now the merge triggers one within a tick once its post-merge step has passed.
func TestDP8TriggerAfterPostMerge(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.merge(t, "t1")
	f.tick(t, d)
	if calls := f.run.Calls(); len(calls) != 0 {
		t.Fatalf("deploy ran during post-merge: %v", calls)
	}
	f.clk.Advance(40 * time.Second)
	f.finish(t, "t1")
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	evs := wantKinds(t, f, "deploy_waiting/post_merge", "deploy_started/post_merge")
	if got := evs[0].Detail; got != "task t1 is in post-merge" {
		t.Errorf("waiting detail = %q", got)
	}
	want := model.Attrs{model.AttrReason: string(model.WaitPostMerge), model.AttrWaitedS: "40", model.AttrMerges: "1",
		model.AttrFrom: running}
	if diff := cmp.Diff(want, evs[1].Attrs); diff != "" {
		t.Errorf("deploy_started attrs (-want +got):\n%s", diff)
	}
	if evs[1].Project != proj {
		t.Errorf("deploy_started project = %q, want %q", evs[1].Project, proj)
	}
	f.run.Done()
}

// see SCENARIOS DP-8: merges that come in before the trigger share it; no new merge, no second trigger.
func TestDP8MergesShareOneTrigger(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.tick(t, d)
	wantKinds(t, f)
	for _, id := range []string{"t1", "t2"} {
		f.merge(t, id)
		f.finish(t, id)
	}
	f.clk.Advance(time.Minute)
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	f.tick(t, d)
	evs := wantKinds(t, f, "deploy_started/none")
	if got := evs[0].Attrs[model.AttrMerges]; got != "2" {
		t.Errorf("merges = %q, want 2", got)
	}
	cmd := f.run.Calls()[0]
	if cmd.Dir != f.dir || !strings.Contains(strings.Join(cmd.Env, " "), "FANIN_STATE_DIR="+f.dir) {
		t.Errorf("deploy command dir %q env %v; want the state dir", cmd.Dir, cmd.Env)
	}
	f.run.Done()
}

// see SCENARIOS DP-8: the loop wakes on a store change, not on the next interval.
func TestDP8RunWakesOnMerge(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.run.Expect(argv, testutil.Reply{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	safego.Go(ctx, slog.New(slog.DiscardHandler), func(c context.Context) {
		defer close(done)
		d.Run(c)
	})
	f.merge(t, "t1")
	f.finish(t, "t1")
	for {
		changed := f.st.Changed()
		if evs := f.deployEvents(t); len(evs) > 0 && evs[len(evs)-1].Type == model.EventDeployStarted {
			break
		}
		<-changed
	}
	cancel()
	<-done
	f.run.Done()
}

// see SCENARIOS DP-9: a merge in flight holds the trigger back, recorded once per change; an expired lock does not.
func TestDP9MergeLockHoldsTriggerBack(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.merge(t, "t1")
	f.finish(t, "t1")
	f.task(t, "t2", model.TaskGating)
	if err := f.st.AcquireLock(t.Context(), store.LockRequest{Project: proj, Holder: "t2", Lease: 10 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	f.tick(t, d)
	f.tick(t, d)
	evs := wantKinds(t, f, "deploy_waiting/merge")
	if got := evs[0].Detail; got != "project fanin is locked by t2" {
		t.Errorf("waiting detail = %q", got)
	}
	f.clk.Advance(10 * time.Minute)
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	evs = wantKinds(t, f, "deploy_waiting/merge", "deploy_started/merge")
	if got := evs[1].Attrs[model.AttrWaitedS]; got != "600" {
		t.Errorf("waited_s = %q, want 600", got)
	}
	f.run.Done()
}

// see SCENARIOS DP-9: activities and spawns do not hold the trigger back (the deploy's drain waits for them); while
// the deploy drains, fanind records what it waits on, and the start after it records deployed with that reason.
func TestDP9DrainWaitAndDeployed(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.task(t, "t3", model.TaskGating)
	if _, err := f.st.TakeLease(t.Context(), store.LeaseRequest{Project: proj, TaskID: "t3", Kind: model.LeaseReview,
		Subject: "head", Term: 30 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	f.merge(t, "t1")
	f.finish(t, "t1")
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	f.drain.Start()
	f.clk.Advance(5 * time.Minute)
	f.tick(t, d)
	f.tick(t, d)
	evs := wantKinds(t, f, "deploy_started/none", "deploy_waiting/activity")
	if got := evs[1].Detail; got != "review of task t3 is in flight" {
		t.Errorf("waiting detail = %q", got)
	}
	f.run.Done()

	f.clk.Advance(3 * time.Minute)
	f.drain = drain.New()
	next := f.deployer(t, newer)
	f.tick(t, next)
	f.tick(t, next)
	evs = wantKinds(t, f, "deploy_started/none", "deploy_waiting/activity", "deployed/activity")
	want := model.Attrs{model.AttrReason: "activity", model.AttrFrom: running, model.AttrHead: newer,
		model.AttrWaitedS: "480", model.AttrSinceMergeS: "480"}
	if diff := cmp.Diff(want, evs[2].Attrs); diff != "" {
		t.Errorf("deployed attrs (-want +got):\n%s", diff)
	}
}

// see SCENARIOS DP-9: an operator's drain without a pending self-deploy triggers nothing.
func TestDP9OperatorDrainTriggersNothing(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.merge(t, "t1")
	f.finish(t, "t1")
	f.drain.Start()
	f.tick(t, d)
	wantKinds(t, f)
	f.run.Done()
}

// see SCENARIOS RP-53, DP-9: the verify hold of an operator's drain triggers no deploy either, and the hold of a
// triggered one is recorded as its wait, never as a second trigger.
func TestRP53VerifyHoldIsADrain(t *testing.T) {
	hold := func(t *testing.T, f *fixture) {
		t.Helper()
		if _, err := f.drain.BeginVerify("r9"); err != nil {
			t.Fatal(err)
		}
		f.drain.Start()
		if f.drain.On() {
			t.Fatal("the drain skipped the hold")
		}
	}
	t.Run("RP-53_an_operators_hold_triggers_nothing", func(t *testing.T) {
		f := newFixture(t)
		d := f.deployer(t, running)
		f.merge(t, "t1")
		f.finish(t, "t1")
		hold(t, f)
		f.tick(t, d)
		wantKinds(t, f)
		if _, err := f.drain.Cancel(); err != nil {
			t.Fatal(err)
		}
		f.run.Expect(argv, testutil.Reply{})
		f.tick(t, d)
		wantKinds(t, f, "deploy_started/none")
		f.run.Done()
	})
	t.Run("RP-53_the_hold_of_a_triggered_deploy_is_its_wait", func(t *testing.T) {
		f := newFixture(t)
		d := f.deployer(t, running)
		f.merge(t, "t1")
		f.finish(t, "t1")
		f.run.Expect(argv, testutil.Reply{})
		f.tick(t, d)
		hold(t, f)
		f.clk.Advance(5 * time.Minute)
		f.tick(t, d)
		f.tick(t, d)
		evs := wantKinds(t, f, "deploy_started/none", "deploy_waiting/activity")
		if got := evs[1].Detail; got != "verify of run r9 is in flight" {
			t.Errorf("waiting detail = %q, want the verify", got)
		}
		f.run.Done()
	})
}

// see SCENARIOS DP-10: a trigger lost to a restart between the merge and the trigger fires on the next start, since
// the state is the event log, not memory.
func TestDP10LostTriggerFiresOnNextStart(t *testing.T) {
	path := storetest.Path(t)
	clk := clock.NewManual(t0)
	st := storetest.OpenFile(t, path, clk, nil)
	f := &fixture{st: st, clk: clk, run: testutil.NewRecordingRunner(t), drain: drain.New(), dir: t.TempDir()}
	f.merge(t, "t1")
	f.finish(t, "t1")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	f.st = storetest.OpenFile(t, path, clk, nil)
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, f.deployer(t, running))
	wantKinds(t, f, "deploy_started/none")
	f.run.Done()
}

// see SCENARIOS DP-10: a deploy that ended without a restart while fanind is still behind is not_restarted, and a
// retry fires after retry_after; a deploy that had nothing to deploy is no failure.
func TestDP10DeployEndedWithoutRestart(t *testing.T) {
	for _, tc := range []struct {
		name   string
		merged string
		want   []string
	}{
		{"build_failed_still_behind", newer, []string{"deploy_started/none", "deploy_failed/not_restarted",
			"deploy_waiting/retry"}},
		{"nothing_to_deploy", "", []string{"deploy_started/none"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			d := f.deployer(t, running)
			f.merge(t, "t1")
			f.finish(t, "t1")
			f.run.Expect(argv, testutil.Reply{})
			f.tick(t, d)
			if tc.merged != "" {
				if err := deploy.Write(f.dir, deploy.State{Merged: tc.merged}); err != nil {
					t.Fatal(err)
				}
			}
			f.clk.Advance(selfdeploy.StartGrace - time.Second)
			f.tick(t, d)
			wantKinds(t, f, "deploy_started/none")
			f.clk.Advance(time.Second)
			f.tick(t, d)
			f.tick(t, d)
			wantKinds(t, f, tc.want...)
			f.run.Done()
		})
	}
}

// see SCENARIOS DP-11: a deploy command that fails is deploy_failed with the error, and fanind retries after
// retry_after, recording the retry wait once.
func TestDP11CommandFailsAndRetries(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.merge(t, "t1")
	f.finish(t, "t1")
	f.run.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: "Unit fanin-self-deploy.service already exists."})
	f.tick(t, d)
	evs := wantKinds(t, f, "deploy_started/none", "deploy_failed/command")
	if got := evs[1].Detail; !strings.Contains(got, "already exists") {
		t.Errorf("failed detail = %q, want the command's error", got)
	}
	f.clk.Advance(retryAfter - time.Second)
	f.tick(t, d)
	f.tick(t, d)
	wantKinds(t, f, "deploy_started/none", "deploy_failed/command", "deploy_waiting/retry")
	f.clk.Advance(time.Second)
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	evs = wantKinds(t, f, "deploy_started/none", "deploy_failed/command", "deploy_waiting/retry",
		"deploy_started/retry")
	if got := evs[3].Attrs[model.AttrMerges]; got != "0" {
		t.Errorf("retry merges = %q, want 0", got)
	}
	f.run.Done()
}

// see SCENARIOS DP-11: a restart blocked past DrainLimit is deploy_failed not_restarted naming the blocker, and the
// deploy is triggered again after retry_after.
func TestDP11RestartBlocked(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.merge(t, "t1")
	f.finish(t, "t1")
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	end, err := f.drain.BeginVerify("r9")
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	f.drain.Start()
	f.clk.Advance(selfdeploy.DrainLimit)
	f.tick(t, d)
	evs := wantKinds(t, f, "deploy_started/none", "deploy_failed/not_restarted")
	if got := evs[1].Detail; !strings.Contains(got, "verify of run r9 is in flight") {
		t.Errorf("failed detail = %q, want the blocker", got)
	}
	f.clk.Advance(retryAfter)
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	wantKinds(t, f, "deploy_started/none", "deploy_failed/not_restarted", "deploy_started/retry")
	f.run.Done()
}

// see SCENARIOS DP-11: a store that cannot be read or written is an error, never a trigger.
func TestDP11StoreErrorIsNoTrigger(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		f := newFixture(t)
		d := f.deployer(t, running)
		f.merge(t, "t1")
		f.finish(t, "t1")
		if err := f.st.Close(); err != nil {
			t.Fatal(err)
		}
		if err := d.Tick(t.Context()); err == nil {
			t.Fatal("Tick on a closed store = nil, want an error")
		}
		f.run.Done()
	})
	t.Run("write", func(t *testing.T) {
		clk := clock.NewManual(t0)
		st := storetest.OpenFile(t, storetest.Path(t), clk, func(_ int, op string) error {
			if strings.Contains(op, string(model.EventDeployStarted)) {
				return errDisk
			}
			return nil
		})
		f := &fixture{st: st, clk: clk, run: testutil.NewRecordingRunner(t), drain: drain.New(), dir: t.TempDir()}
		d := f.deployer(t, running)
		f.merge(t, "t1")
		f.finish(t, "t1")
		if err := d.Tick(t.Context()); !errors.Is(err, errDisk) {
			t.Fatalf("Tick = %v, want %v", err, errDisk)
		}
		wantKinds(t, f)
		f.run.Done()
	})
}

// see SCENARIOS DP-12: a deployer needs a hex running commit, a project, a command and a positive retry_after.
func TestDP12NewRefusesBadDeps(t *testing.T) {
	f := newFixture(t)
	good := selfdeploy.Deps{Project: proj, Command: command, RetryAfter: retryAfter, Store: f.st, Runner: f.run,
		Clock: f.clk, Running: running, StateDir: f.dir}
	for name, edit := range map[string]func(*selfdeploy.Deps){
		"unknown_commit": func(d *selfdeploy.Deps) { d.Running = "unknown" },
		"no_project":     func(d *selfdeploy.Deps) { d.Project = "" },
		"no_command":     func(d *selfdeploy.Deps) { d.Command = "" },
		"no_retry":       func(d *selfdeploy.Deps) { d.RetryAfter = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			deps := good
			edit(&deps)
			if _, err := selfdeploy.New(deps); !errors.Is(err, selfdeploy.ErrConfig) {
				t.Fatalf("New = %v, want ErrConfig", err)
			}
		})
	}
}

// liveRun creates a run of task id in state.
func (f *fixture) liveRun(t *testing.T, id string, state model.RunState) {
	t.Helper()
	f.do(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: model.RunID("r-" + id), TaskID: model.TaskID(id), Number: 1, State: state})
	})
}

// see SCENARIOS DP-16: while a drained deploy runs, the live run of a merged, undeployed task is a wait that names
// the run; a live run of a task that is not pending is not; the deploy goes on once the run ended.
func TestDP16LiveRunOfMergedTaskWaits(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.task(t, "t9", model.TaskRunning) // not pending: survives the restart
	f.liveRun(t, "t9", model.RunWorking)
	f.merge(t, "t1")
	f.finish(t, "t1")
	f.liveRun(t, "t1", model.RunWorking)
	if err := deploy.MarkMerged(f.dir, newer, "t1"); err != nil {
		t.Fatal(err)
	}
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	f.drain.Start()
	f.tick(t, d)
	f.tick(t, d)
	evs := wantKinds(t, f, "deploy_started/none", "deploy_waiting/activity")
	if got, want := evs[1].Detail, "run r-t1 of merged task t1 is still live; its fix is not deployed"; got != want {
		t.Errorf("waiting detail = %q, want %q", got, want)
	}
	f.run.Done()

	f.do(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, "r-t1", model.RunFailed, "")
	})
	f.clk.Advance(time.Minute)
	f.tick(t, d)
	evs = wantKinds(t, f, "deploy_started/none", "deploy_waiting/activity", "deploy_waiting/build")
	if got := evs[2].Detail; strings.Contains(got, "r-t9") || strings.Contains(got, "r-t1") {
		t.Errorf("build detail = %q, want no live run", got)
	}
}

// see SCENARIOS DP-16: an unreadable deploy record is an error, never a ready phase list.
func TestDP16UnreadableRecordIsAnError(t *testing.T) {
	f := newFixture(t)
	d := f.deployer(t, running)
	f.merge(t, "t1")
	f.finish(t, "t1")
	f.run.Expect(argv, testutil.Reply{})
	f.tick(t, d)
	f.drain.Start()
	if err := os.WriteFile(deploy.Path(f.dir), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := d.Tick(t.Context()); err == nil {
		t.Fatal("Tick read a corrupt record without error")
	}
	wantKinds(t, f, "deploy_started/none")
}
