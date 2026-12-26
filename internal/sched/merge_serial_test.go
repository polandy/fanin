package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	hookCmd  = "/srv/alpha/deploy.sh"
	stateDir = "/var/lib/fanin"
	hookLast = "deploy: host unreachable"
	lockWait = time.Hour
	// hookLimit outlasts every clock advance of the lock tests, so only MG-10 times a hook out.
	hookLimit  = 100 * time.Hour
	lockLease  = 10 * time.Minute
	prSecond   = 43
	prThird    = 44
	checkBuild = "build"
	// The merge log lines of the two PRs.
	merged42 = "merge #42"
	hooked42 = "hook #42"
	merged43 = "merge #43"
	hooked43 = "hook #43"
)

var (
	errMerge  = errors.New("merge refused: base moved")
	errBaseCI = errors.New("forge down")
	errPrompt = errors.New("pane closed")
)

// mergeLog orders the merges and hook runs of one test.
type mergeLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *mergeLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
}

func (l *mergeLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// fakeMerger logs each merge with the head it is bound to and fails it with err; a merge without a head is
// forge.ErrNoHead and merges nothing. greenHeads, when set, gives the heads of the green verdicts of pr: a merge
// bound to another head is recorded in unbound (SCENARIOS MG-20).
type fakeMerger struct {
	log        *mergeLog
	mu         sync.Mutex
	err        error
	first      error
	during     func()
	heads      []string
	greenHeads func(pr int) []string
	// bindMu guards unbound apart from mu.
	bindMu  sync.Mutex
	unbound []string
}

func (f *fakeMerger) Merge(_ context.Context, _ config.Project, pr int, head string) error {
	offLoop("Merger.Merge")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads = append(f.heads, head)
	if head == "" {
		return fmt.Errorf("%w: PR #%d", forge.ErrNoHead, pr)
	}
	if f.greenHeads != nil && !slices.Contains(f.greenHeads(pr), head) {
		f.bindMu.Lock()
		f.unbound = append(f.unbound, fmt.Sprintf("#%d@%s not in %v", pr, head, f.greenHeads(pr)))
		f.bindMu.Unlock()
	}
	f.log.add("merge #" + strconv.Itoa(pr))
	if during := f.during; during != nil {
		f.mu.Unlock()
		during()
		f.mu.Lock()
	}
	if first := f.first; first != nil {
		f.first = nil
		return first
	}
	return f.err
}

func (f *fakeMerger) boundHeads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.heads...)
}

// fakeHookRunner logs each hook run and fails it with err; while hold is set, a run signals on in and waits for
// hold to close or its ctx to end.
type fakeHookRunner struct {
	log  *mergeLog
	mu   sync.Mutex
	cmds []runtime.Cmd
	err  error
	hold chan struct{}
	in   chan struct{}
}

func (f *fakeHookRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	offLoop("HookRunner.Run")
	f.mu.Lock()
	f.cmds = append(f.cmds, cmd)
	err, hold := f.err, f.hold
	f.mu.Unlock()
	f.log.add("hook #" + envOf(cmd, hook.EnvPR))
	if hold != nil {
		f.in <- struct{}{}
		select {
		case <-hold:
		case <-ctx.Done():
			return runtime.Result{}, ctx.Err()
		}
	}
	if err != nil {
		return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 1, StderrTail: "step 1\n" + hookLast + "\n"}
	}
	return runtime.Result{}, nil
}

// envOf is the value of key in cmd's environment; "" without it.
func envOf(cmd runtime.Cmd, key string) string {
	for _, e := range cmd.Env {
		if v, ok := strings.CutPrefix(e, key+"="); ok {
			return v
		}
	}
	return ""
}

func (f *fakeHookRunner) calls() []runtime.Cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runtime.Cmd(nil), f.cmds...)
}

func (f *fakeHookRunner) set(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// fakeBaseCI answers from a queue of base heads whose last answer repeats, or fails with err.
type fakeBaseCI struct {
	mu      sync.Mutex
	answers []forge.BranchHead
	err     error
	reads   int
	// started gets a value as a read begins and release, when set, holds each read until it is closed.
	started chan struct{}
	release chan struct{}
}

func (f *fakeBaseCI) BaseChecks(context.Context, config.Project) (forge.BranchHead, error) {
	offLoop("BaseCI.BaseChecks")
	if f.started != nil {
		f.started <- struct{}{}
	}
	if f.release != nil {
		<-f.release
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.err != nil {
		return forge.BranchHead{}, f.err
	}
	if len(f.answers) == 0 {
		return forge.BranchHead{}, nil
	}
	return f.answers[min(f.reads, len(f.answers))-1], nil
}

// set replaces the queue of base heads.
func (f *fakeBaseCI) set(heads ...forge.BranchHead) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers, f.reads = heads, 0
}

func (f *fakeBaseCI) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// The base heads of the fake forge.
const (
	redSHA   = "aaa111"
	greenSHA = "bbb222"
)

func redBase() forge.BranchHead {
	return forge.BranchHead{SHA: redSHA, Checks: []forge.Check{{Name: "ci", State: forge.CheckSuccess},
		{Name: checkBuild, State: forge.CheckFailure}}}
}

func greenBase() forge.BranchHead {
	return forge.BranchHead{SHA: greenSHA, Checks: []forge.Check{{Name: checkBuild, State: forge.CheckSuccess}}}
}

// mergeConfig is testConfig with alpha merging under a hook and four slots.
func mergeConfig() config.Config {
	cfg := testConfig()
	p := &cfg.Projects[0]
	p.MaxParallel = 4
	p.PostMergeHook = hookCmd
	p.PostMergeHookTimeout = config.Duration(hookLimit)
	p.Merge = config.Merge{LockWait: config.Duration(lockWait), LockLease: config.Duration(lockLease), MovedRounds: 3}
	return cfg
}

// mergeRig is a harness with a merger, a real hook on a fake runner and a green forge.
type mergeRig struct {
	*harness
	log   *mergeLog
	m     *fakeMerger
	hr    *fakeHookRunner
	f     *fakeForge
	waits chan struct{}
	waitN atomic.Int32
	// bw is the branch work a rig that reads a run's changes wires in.
	bw *fakeBranchWork
}

func newMergeRig(t *testing.T, cfg config.Config, opts ...store.Option) *mergeRig {
	t.Helper()
	log := &mergeLog{}
	r := &mergeRig{harness: newHarness(t, cfg, opts...), log: log, m: &fakeMerger{log: log},
		hr: &fakeHookRunner{log: log, in: make(chan struct{}, 4)}, f: &fakeForge{prs: []forge.PR{greenPR()}},
		waits: make(chan struct{}, 1)}
	r.gates = &fakeGates{forge: r.f}
	r.merger, r.hookRun, r.stateDir = r.m, r.hr, stateDir
	r.m.greenHeads = r.greenHeads
	t.Cleanup(func() {
		r.m.bindMu.Lock()
		defer r.m.bindMu.Unlock()
		if len(r.m.unbound) > 0 {
			t.Errorf("merges bound to a head no green verdict passed: %v", r.m.unbound)
		}
	})
	r.st.OnLockWait(func() {
		r.waitN.Add(1)
		select {
		case r.waits <- struct{}{}:
		default:
		}
	})
	return r
}

// greenHeads reads the heads of every green gate verdict recorded for pr.
func (r *mergeRig) greenHeads(pr int) []string {
	defer inFake()()
	evs, err := r.st.EventsAfter(context.Background(), 0, 1<<20)
	if err != nil {
		return []string{"unreadable: " + err.Error()}
	}
	var heads []string
	for _, ev := range evs {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		v, err := model.GateVerdictOf(ev)
		if err == nil && v.State == model.VerdictGreen && v.PR == pr {
			heads = append(heads, v.Head)
		}
	}
	return heads
}

// await lets the loop step until ch signals.
func (h *harness) await(ch <-chan struct{}) {
	h.t.Helper()
	for {
		select {
		case <-ch:
			return
		case <-h.waiting:
		case err := <-h.done:
			h.t.Fatalf("Run returned early: %v", err)
		}
	}
}

// blockHook makes every hook run wait until the returned release is called.
func (r *mergeRig) blockHook() (release func()) {
	hold := make(chan struct{})
	r.hr.mu.Lock()
	r.hr.hold = hold
	r.hr.mu.Unlock()
	return func() { close(hold) }
}

// ready starts an analysis that reports pr and waits for its green verdict.
func (r *mergeRig) ready(id model.TaskID, pr int) model.Run {
	r.t.Helper()
	return r.readyAll([]model.TaskID{id}, pr)[0]
}

// readyAll starts the analyses ids before any of them holds a PR (CH-8), then reports prs[i] for ids[i] and waits
// for each green verdict.
func (r *mergeRig) readyAll(ids []model.TaskID, prs ...int) []model.Run {
	r.t.Helper()
	runs := make([]model.Run, len(ids))
	for i, id := range ids {
		runs[i] = r.startAnalysis(id)
	}
	for i, id := range ids {
		r.report(runs[i], model.Result{Kind: model.ResultDonePR, PR: prs[i]})
		r.until(r.hasEvent(id, model.EventGateVerdict))
	}
	return runs
}

// reportOwnerPR reports pr for the running owner PR task id; its green gate merges it without a go.
func (r *mergeRig) reportOwnerPR(id model.TaskID, pr int) model.Run {
	r.t.Helper()
	r.until(r.runIn(RunID(id, 1), model.RunWorking))
	run := r.run(RunID(id, 1))
	r.report(run, model.Result{Kind: model.ResultDonePR, PR: pr})
	return run
}

func (r *mergeRig) owner() *owner.Service {
	return owner.New(r.st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
}

// sessionGo gives the owner's go for id through a confirmation approved in the confirm session.
func (r *mergeRig) sessionGo(ctx context.Context, id model.TaskID) error {
	r.t.Helper()
	c, err := r.owner().RequestGo(ctx, id, model.ConfirmAsk{Origin: model.ConfirmOriginWeb})
	if err != nil {
		return err
	}
	return r.owner().Approve(ctx, c.ID, model.ConfirmBySession)
}

// armGateTimer arms a gate poll timer of id that is due now.
func (r *mergeRig) armGateTimer(id model.TaskID) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: id, Kind: gate.TimerPoll, DueAt: r.clk.Now()})
		return err
	})
}

// goMerge gives the owner's go for id.
func (r *mergeRig) goMerge(id model.TaskID) {
	r.t.Helper()
	if err := r.owner().Go(r.t.Context(), id); err != nil {
		r.t.Fatal(err)
	}
}

// ghostLock takes the project lock for a holder that never renews it.
func (r *mergeRig) ghostLock() {
	r.t.Helper()
	if err := r.st.AcquireLock(r.t.Context(), store.LockRequest{Project: projAlpha, Holder: "gone",
		Lease: lockLease}); err != nil {
		r.t.Fatal(err)
	}
}

// releaseGhost frees the ghost lock without a clock jump, so no reconcile pass runs alongside the woken merge.
func (r *mergeRig) releaseGhost() {
	r.t.Helper()
	if err := r.st.ReleaseLock(r.t.Context(), projAlpha, "gone"); err != nil {
		r.t.Fatal(err)
	}
}

func (r *mergeRig) holds() []model.Hold {
	r.t.Helper()
	hs, err := r.st.Holds(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	return hs
}

func TestMerge(t *testing.T) {
	parallel(t)
	t.Run("MG-1_one_merge_runs_the_hook_once_with_the_env_without_re-gate_or_wait", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		run := r.ready("a1", prNumber)
		reads := r.f.prReads()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		want := []runtime.Cmd{{Argv: []string{hook.Shell, hook.ShellFlag, hookCmd}, Dir: stateDir, Timeout: hookLimit,
			Env: []string{hook.EnvProject + "=" + projAlpha, hook.EnvPR + "=42", hook.EnvMergeSHA + "=" + headFirst,
				hook.EnvHookRunID + "=a1-abc123", hook.EnvTaskID + "=a1", hook.EnvHookAttempt + "=1"}}}
		if diff := cmp.Diff(want, r.hr.calls()); diff != "" {
			t.Errorf("hook runs (-want +got):\n%s", diff)
		}
		if got := r.f.prReads(); got != reads {
			t.Errorf("PR reads = %d, want %d: no re-gate without a wait", got, reads)
		}
		if n := r.waitN.Load(); n != 0 {
			t.Errorf("lock waits = %d, want none", n)
		}
		if got := r.lastDetail("a1"); got != MergedDetail+"#42" {
			t.Errorf("task detail = %q, want %q", got, MergedDetail+"#42")
		}
		if got := r.run(run.ID).State; got != model.RunSucceeded {
			t.Errorf("run state = %s, want %s", got, model.RunSucceeded)
		}
		r.until(r.stopped(run.Worker.Agent))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
		if locks, err := r.st.Locks(t.Context()); err != nil || len(locks) != 0 {
			t.Errorf("locks = %+v %v, want the lock released", locks, err)
		}
	})

	t.Run("MG-1_no_merger_merges_nothing_on_the_go", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.merger = nil
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.quiet()
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-2_a_taken_lock_waits_then_re-gates_after_the_other_hook", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		release := r.blockHook()
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a1")
		r.await(r.hr.in)
		r.goMerge("a2")
		r.await(r.waits)
		reads := r.f.prReads()
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges while #42's hook runs (-want +got):\n%s", diff)
		}
		release()
		r.until(r.taskIn("a2", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42, merged43, hooked43}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if got := r.f.prReads(); got != reads+1 {
			t.Errorf("PR reads = %d, want %d: one re-gate after the wait", got, reads+1)
		}
	})

	t.Run("MG-19_a_re-gate_that_finds_a_draft_merges_nothing_and_gates_again", func(t *testing.T) {
		draft := greenPR()
		draft.Draft = true
		r := newMergeRig(t, mergeConfig())
		r.f.prs = []forge.PR{greenPR(), greenPR(), draft, draft}
		release := r.blockHook()
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a1")
		r.await(r.hr.in)
		r.goMerge("a2")
		r.await(r.waits)
		reads := r.f.prReads()
		release()
		r.until(func() bool { return r.f.prReads() >= reads+2 })
		r.quiet()
		if got := r.log.all(); slices.Contains(got, merged43) {
			t.Fatalf("merges = %v, want no merge of the draft #43", got)
		}
		if got := r.task("a2").State; got != model.TaskGating {
			t.Errorf("a2 = %s, want gating", got)
		}
	})

	t.Run("MG-2_a_red_re-gate_nudges_instead_of_merging_and_the_next_green_merges", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.f.prs = []forge.PR{greenPR(), greenPR(), redPR(), greenPR()}
		release := r.blockHook()
		r.start()
		run := r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)[1]
		r.goMerge("a1")
		r.await(r.hr.in)
		r.goMerge("a2")
		r.await(r.waits)
		release()
		r.until(r.taskIn("a2", model.TaskRunning))
		if got := r.lastDetail("a2"); !strings.HasPrefix(got, RegateDetail+"#43 RED") {
			t.Errorf("task detail = %q, want %s#43 RED", got, RegateDetail)
		}
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want %s", got, model.RunWorking)
		}
		r.until(func() bool { return len(r.rt.sent(run.Worker.Agent)) > 0 })
		if sent := r.rt.sent(run.Worker.Agent); !strings.Contains(sent[len(sent)-1], "#43 RED") {
			t.Errorf("nudge = %q, want the re-gate's reasons", sent[len(sent)-1])
		}
		if diff := cmp.Diff([]string{string(prompt.NudgeRegate)}, r.events("a2", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		if got := r.log.all(); slices.Contains(got, merged43) {
			t.Fatalf("merges = %v, want no merge of a red #43", got)
		}
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prSecond})
		r.until(r.taskIn("a2", model.TaskDone))
		if got := r.log.all(); !slices.Contains(got, merged43) {
			t.Errorf("merges = %v, want #43 merged on the standing go", got)
		}
	})

	t.Run("MG-2_a_pending_re-gate_reads_again_and_merges_once_green", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := newMergeRig(t, cfg)
		r.f.prs = []forge.PR{greenPR(), pendingPR(), pendingPR(), greenPR()}
		r.start()
		r.ready("a1", prNumber)
		r.ghostLock()
		r.goMerge("a1")
		r.await(r.waits)
		r.advance(lockLease)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		if got := r.log.all(); len(got) != 0 {
			t.Fatalf("merges = %v, want none while the re-gate is pending", got)
		}
		r.advance(30 * time.Minute)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-23_a_re-gate_does_not_wait_again_on_an_advisory_check", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.gates = &fakeGates{forge: r.f, required: []string{"ci"}}
		advisory := greenPR()
		advisory.Checks = append(advisory.Checks, forge.Check{Name: "CodeQL", State: forge.CheckPending, Queued: true})
		r.f.prs = []forge.PR{greenPR(), advisory}
		r.start()
		r.ready("a1", prNumber)
		r.ghostLock()
		r.goMerge("a1")
		r.await(r.waits)
		r.advance(lockLease)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-2_a_lock_held_past_the_wait_goes_to_the_owner_naming_holder_and_duration", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Merge.LockLease = config.Duration(2 * lockWait)
		r := newMergeRig(t, cfg)
		r.blockHook()
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a1")
		r.await(r.hr.in)
		r.goMerge("a2")
		r.await(r.waits)
		r.advance(lockWait)
		r.until(r.taskIn("a2", model.TaskNeedsOwner))
		got := r.lastDetail("a2")
		for _, part := range []string{MergeErrorDetail + "#43", "a1", lockWait.String()} {
			if !strings.Contains(got, part) {
				t.Errorf("task detail = %q, want it to name %q", got, part)
			}
		}
		if got := r.log.all(); slices.Contains(got, merged43) {
			t.Errorf("merges = %v, want no merge of #43", got)
		}
	})

	t.Run("MG-3_a_lock_lost_inside_the_hook_still_ends_the_merged_task", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		release := r.blockHook()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(r.hr.in)
		if err := r.st.ReleaseLock(t.Context(), projAlpha, "a1"); err != nil {
			t.Fatal(err)
		}
		r.advance(lockLease / 2)
		release()
		done := r.taskIn("a1", model.TaskDone)
		r.until(func() bool { return done() || r.logged(stepFailed)() })
		if !done() {
			t.Fatalf("task state = %s, want %s: the PR is merged", r.task("a1").State, model.TaskDone)
		}
		if got := r.lastDetail("a1"); got != MergedDetail+"#42" {
			t.Errorf("task detail = %q, want %q", got, MergedDetail+"#42")
		}
	})

	t.Run("MG-3_an_expired_lease_frees_the_lock", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.ready("a1", prNumber)
		r.ghostLock()
		r.goMerge("a1")
		r.await(r.waits)
		r.advance(lockLease)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-4_a_failed_hook_counts_the_PR_merged_and_holds_every_other_merge_until_lifted", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.hr.set(errMerge)
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2", "a3"}, prNumber, prSecond, prThird)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldMerge || hs[0].Reason != hook.FailedPrefix+hookLast {
			t.Fatalf("holds = %+v, want one merge hold %q", hs, hook.FailedPrefix+hookLast)
		}
		if m := r.events("a1", model.EventMerged); len(m) != 1 {
			t.Errorf("merged events = %v, want #42 merged", m)
		}
		got := r.lastDetail("a1")
		for _, part := range []string{MergeErrorDetail + "#42", hookLast, "fanin hold lift " + hs[0].ID} {
			if !strings.Contains(got, part) {
				t.Errorf("task detail = %q, want it to name %q", got, part)
			}
		}
		r.until(func() bool { return len(r.nt.sent()) > 0 })
		if n := r.nt.sent()[0]; n.TaskID != "a1" || n.Text != got {
			t.Errorf("note = %+v, want the hook failure of a1", n)
		}
		r.goMerge("a2")
		r.goMerge("a3")
		r.until(r.hasEvent("a2", model.EventMergeHeld))
		r.until(r.hasEvent("a3", model.EventMergeHeld))
		held := r.events("a2", model.EventMergeHeld)[0]
		if !strings.HasPrefix(held, PausedDetail+"#43"+MergeHeldNote) || !strings.Contains(held, hs[0].Reason) {
			t.Errorf("held = %q, want paused #43 merge held with the reason", held)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges while held (-want +got):\n%s", diff)
		}
		r.hr.set(nil)
		if err := r.owner().LiftHold(t.Context(), hs[0].ID); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a2", model.TaskDone))
		r.until(r.taskIn("a3", model.TaskDone))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds after the lift = %+v, want none", hs)
		}
	})

	t.Run("MG-5_a_holder_that_dies_inside_the_hook_keeps_the_hold_and_the_others_pause", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.blockHook()
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a1")
		r.await(r.hr.in)
		r.restart()
		r.st.OnLockWait(func() { r.waits <- struct{}{} })
		hs := r.holds()
		if len(hs) != 1 || hs[0].Reason != hook.RunningReason(prNumber) {
			t.Fatalf("holds = %+v, want the running hold kept", hs)
		}
		r.goMerge("a2")
		r.await(r.waits)
		r.advance(lockLease)
		r.until(r.hasEvent("a2", model.EventMergeHeld))
		if got := r.log.all(); slices.Contains(got, merged43) {
			t.Errorf("merges = %v, want #43 paused", got)
		}
	})

	t.Run("LN-6_two_tasks_of_a_project_never_merge_at_once", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a1")
		r.goMerge("a2")
		r.until(r.taskIn("a1", model.TaskDone))
		r.until(r.taskIn("a2", model.TaskDone))
		got := r.log.all()
		if len(got) != 4 {
			t.Fatalf("merges = %v, want two merges with their hooks", got)
		}
		for i := 0; i < len(got); i += 2 {
			pr := strings.TrimPrefix(got[i], "merge ")
			if got[i+1] != "hook "+pr {
				t.Errorf("merges = %v, want each hook right after its merge", got)
			}
		}
	})
}

func TestMergeCIHold(t *testing.T) {
	parallel(t)
	// redHold has a1's go find the base red: a ci hold with a fix task, which starts.
	redHold := func(t *testing.T, r *mergeRig) model.Hold {
		t.Helper()
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldCI || hs[0].FixTask == "" {
			t.Fatalf("holds = %+v, want one ci hold with a fix task", hs)
		}
		fix := r.task(hs[0].FixTask)
		if !fix.OwnerTask || fix.Title != CIFixTitle+baseMain+": "+checkBuild {
			t.Errorf("fix task = %+v, want an owner task %q", fix, CIFixTitle+baseMain+": "+checkBuild)
		}
		r.until(r.runIn(RunID(fix.ID, 1), model.RunWorking))
		return hs[0]
	}

	t.Run("MG-8_a_red_base_holds_merges_and_fresh_workers_but_lets_the_fix_task_start", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		r.ready("a1", prNumber)
		redHold(t, r)
		r.addTask(ownerTask("q1"))
		r.quiet()
		if runs := r.runs("q1"); len(runs) != 0 {
			t.Errorf("runs of q1 = %+v, want no fresh worker during the ci hold", runs)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-8_a_ci_hold_set_during_the_pick_starts_no_worker", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		holdErr := make(chan error, 1)
		r.pk.during = func() {
			holdErr <- r.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				fix := ownerTask("f1")
				fix.Project, fix.Shape = projAlpha, model.ShapePR
				if err := tx.CreateTask(ctx, fix); err != nil {
					return err
				}
				_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: "red " + baseMain,
					FixTask: "f1"})
				return err
			})
		}
		r.start()
		r.addTask(model.Task{ID: "t1", Title: "loop task", Prompt: "do t1"})
		if err := <-holdErr; err != nil {
			t.Fatal(err)
		}
		r.until(r.runIn(RunID("f1", 1), model.RunWorking))
		r.quiet()
		if runs := r.runs("t1"); len(runs) != 0 {
			t.Errorf("runs of t1 = %+v, want no worker after the hold", runs)
		}
		if got := r.task("t1").State; got != model.TaskQueued {
			t.Errorf("task state = %s, want %s", got, model.TaskQueued)
		}
		if !strings.Contains(r.logs.String(), CIHeldDetail) {
			t.Errorf("logs lack %q", CIHeldDetail)
		}
	})

	t.Run("MG-8_the_fix_merge_lifts_the_hold_and_nudges_the_others_naming_a_failed_nudge", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase(), greenBase()}}
		r.start()
		w1 := r.startOwner("w1")
		w2 := r.startOwner("w2")
		r.rt.mu.Lock()
		r.rt.promptErrs = map[string]error{w2.Worker.Agent: errPrompt}
		r.rt.mu.Unlock()
		r.ready("a1", prNumber)
		h := redHold(t, r)
		r.reportOwnerPR(h.FixTask, prThird)
		r.until(r.taskIn(h.FixTask, model.TaskDone))
		got := r.lastDetail(h.FixTask)
		want := MergedDetail + "#44" + liftNote + h.ID + " lifted, nudged " + w1.Worker.Agent + "; " +
			NudgeFailedDetail + w2.Worker.Agent + " failed: " + errPrompt.Error()
		if got != want {
			t.Errorf("fix detail = %q, want %q", got, want)
		}
		if diff := cmp.Diff([]string{string(prompt.NudgeCIFixed)}, r.events("w1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges of w1 (-want +got):\n%s", diff)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{"merge #44", "hook #44", merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})

	t.Run("MG-8_a_fix_task_without_a_hold_merges_normally", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase(), greenBase()}}
		r.start()
		r.ready("a1", prNumber)
		h := redHold(t, r)
		if err := r.owner().LiftHold(t.Context(), h.ID); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		r.reportOwnerPR(h.FixTask, prThird)
		r.until(r.taskIn(h.FixTask, model.TaskDone))
		if got := r.lastDetail(h.FixTask); got != MergedDetail+"#44" {
			t.Errorf("fix detail = %q, want %q", got, MergedDetail+"#44")
		}
	})
}

func TestMergeFails(t *testing.T) {
	parallel(t)
	t.Run("MG-1_a_failed_merge_goes_to_the_owner_and_runs_no_hook", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.m.err = errMerge
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, errMerge.Error()) {
			t.Errorf("task detail = %q, want the cause", got)
		}
		if c := r.hr.calls(); len(c) != 0 {
			t.Errorf("hook runs = %v, want none", c)
		}
	})

	t.Run("GH-27_a_policy_refused_merge_reads_the_gate_again_and_merges_on_its_green", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.m.first = fmt.Errorf("%w: the base branch policy prohibits the merge", forge.ErrMergePolicy)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.log.all(); !slices.Equal(got, []string{"merge #42", "merge #42", "hook #42"}) {
			t.Errorf("merges = %v, want the refused one and the one after the gate re-read", got)
		}
		if got := r.lastDetail("a1"); strings.Contains(got, MergeErrorDetail) {
			t.Errorf("task detail = %q, want no merge error", got)
		}
	})

	t.Run("GH-27_a_policy_refusal_again_on_a_green_gate_goes_to_the_owner", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.m.err = fmt.Errorf("%w: the base branch policy prohibits the merge", forge.ErrMergePolicy)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, MergeErrorDetail) || !strings.Contains(got, "policy") {
			t.Errorf("task detail = %q, want the merge error with the cause", got)
		}
		if got := r.log.all(); len(got) != 2 {
			t.Errorf("merges = %v, want exactly 2 attempts", got)
		}
	})

	t.Run("GT-15_missing_required_checks_go_to_the_owner_at_once_naming_them", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.m.err = fmt.Errorf("%w: ci/build, ci/e2e", forge.ErrChecksMissing)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		got := r.lastDetail("a1")
		if !strings.Contains(got, "ci/build, ci/e2e") || !strings.Contains(got, "retry the gate") {
			t.Errorf("task detail = %q, want the missing checks and the retry gate hint", got)
		}
		if got := r.log.all(); len(got) != 1 {
			t.Errorf("merge attempts = %v, want exactly 1: no re-gate", got)
		}
	})

	t.Run("MG-2_an_unreadable_re-gate_goes_to_the_owner", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.f.errs = []error{nil, forge.ErrNetwork}
		r.start()
		r.ready("a1", prNumber)
		r.ghostLock()
		r.goMerge("a1")
		r.await(r.waits)
		r.advance(lockLease)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, "re-gate unreadable") {
			t.Errorf("task detail = %q, want the cause", got)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-2_a_re-gate_without_a_forge_reader_goes_to_the_owner", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.gates = nil
		r.start()
		r.ready("a1", prNumber)
		r.ghostLock()
		r.goMerge("a1")
		r.await(r.waits)
		r.advance(lockLease)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, GateUnreadNote) {
			t.Errorf("task detail = %q, want %q", got, GateUnreadNote)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-8_an_unreadable_base_CI_goes_to_the_owner", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{err: errBaseCI}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, errBaseCI.Error()) {
			t.Errorf("task detail = %q, want the cause", got)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-1_a_pane_that_does_not_close_after_the_merge_leaves_the_task_done", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.rt.stopErr = errPaneGone
		r.start()
		run := r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		r.until(r.stopped(run.Worker.Agent))
	})

	t.Run("MG-1_a_go_on_a_task_that_is_not_gating_merges_nothing", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.startAnalysis("a1")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerGo, Project: projAlpha, TaskID: "a1"})
			return err
		})
		r.quiet()
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-1_a_go_on_a_gating_task_without_a_PR_merges_nothing", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		run := r.startAnalysis("a1")
		r.report(run, model.Result{Kind: model.ResultPushed, Branch: "feat/x"})
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
				if err := tx.SetTaskState(ctx, "a1", st, GatingDetail+"#42"); err != nil {
					return err
				}
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerGo, Project: projAlpha, TaskID: "a1"})
			return err
		})
		r.until(r.logged(NoMergePRLog))
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-1_a_task_canceled_inside_the_merge_runs_no_hook", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.m.during = func() {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "owner cancel")
			})
		}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskCanceled))
		r.until(r.logged("record the merge of a1"))
		if c := r.hr.calls(); len(c) != 0 {
			t.Errorf("hook runs = %v, want none", c)
		}
	})

	t.Run("MG-1_an_untakeable_lock_merges_nothing", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Merge.LockLease = 0
		r := newMergeRig(t, cfg)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.logged("take the merge lock of " + projAlpha))
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-1_a_merger_without_hook_or_state_dir_is_refused", func(t *testing.T) {
		_, err := New(Deps{Config: mergeConfig(), Merger: &fakeMerger{log: &mergeLog{}}})
		if !errors.Is(err, ErrMergeDeps) {
			t.Errorf("New = %v, want ErrMergeDeps", err)
		}
	})
}

func TestMergePostMergeFail(t *testing.T) {
	parallel(t)
	const hookTimeout = 2 * time.Minute
	stopAll := func() config.Config {
		cfg := mergeConfig()
		cfg.Projects[0].PostMergeFail = config.PostMergeFailStopAll
		return cfg
	}

	t.Run("MG-9_hold_merges_keeps_fresh_workers_starting_after_a_failed_hook", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.hr.set(errMerge)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if hs := r.holds(); len(hs) != 1 || hs[0].Kind != model.HoldMerge {
			t.Fatalf("holds = %+v, want one merge hold", hs)
		}
		r.addTask(ownerTask("q1"))
		r.until(r.runIn(RunID("q1", 1), model.RunWorking))
	})

	t.Run("MG-9_stop_all_stops_fresh_workers_after_a_failed_hook_and_the_lift_resumes_them", func(t *testing.T) {
		r := newMergeRig(t, stopAll())
		r.hr.set(errMerge)
		r.start()
		running := r.startOwner("w1")
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldStop || hs[0].Reason != hook.FailedPrefix+hookLast {
			t.Fatalf("holds = %+v, want one stop hold %q", hs, hook.FailedPrefix+hookLast)
		}
		got := r.lastDetail("a1")
		for _, part := range []string{hookLast, "new workers", "fanin hold lift " + hs[0].ID} {
			if !strings.Contains(got, part) {
				t.Errorf("task detail = %q, want it to name %q", got, part)
			}
		}
		r.addTask(ownerTask("q1"))
		r.quiet()
		if runs := r.runs("q1"); len(runs) != 0 {
			t.Errorf("runs of q1 = %+v, want no fresh worker during the stop hold", runs)
		}
		if got := r.run(running.ID).State; got != model.RunWorking {
			t.Errorf("running worker = %s, want it still %s", got, model.RunWorking)
		}
		if err := r.owner().LiftHold(t.Context(), hs[0].ID); err != nil {
			t.Fatal(err)
		}
		r.until(r.runIn(RunID("q1", 1), model.RunWorking))
	})

	t.Run("MG-9_a_stop_hold_set_during_the_pick_starts_no_worker", func(t *testing.T) {
		r := newMergeRig(t, stopAll())
		holdErr := make(chan error, 1)
		r.pk.during = func() {
			holdErr <- r.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldStop,
					Reason: hook.FailedPrefix + hookLast})
				return err
			})
		}
		r.start()
		r.addTask(model.Task{ID: "t1", Title: "loop task", Prompt: "do t1"})
		if err := <-holdErr; err != nil {
			t.Fatal(err)
		}
		r.until(r.logged(StopHeldDetail))
		r.quiet()
		if runs := r.runs("t1"); len(runs) != 0 {
			t.Errorf("runs of t1 = %+v, want no worker after the hold", runs)
		}
	})

	t.Run("MG-9_stop_all_keeps_the_stop_hold_of_a_holder_that_dies_inside_the_hook", func(t *testing.T) {
		r := newMergeRig(t, stopAll())
		r.blockHook()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(r.hr.in)
		r.restart()
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldStop || hs[0].Reason != hook.RunningReason(prNumber) {
			t.Fatalf("holds = %+v, want the running stop hold kept", hs)
		}
		r.addTask(ownerTask("q1"))
		r.quiet()
		if runs := r.runs("q1"); len(runs) != 0 {
			t.Errorf("runs of q1 = %+v, want no fresh worker", runs)
		}
	})

	t.Run("MG-10_a_hook_past_post_merge_hook_timeout_fails_and_holds", func(t *testing.T) {
		cfg := stopAll()
		cfg.Projects[0].PostMergeHookTimeout = config.Duration(hookTimeout)
		r := newMergeRig(t, cfg)
		r.blockHook()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(r.hr.in)
		r.advance(hookTimeout)
		r.until(r.taskIn("a1", model.TaskDone))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldStop || hs[0].Reason != hook.FailedPrefix+hook.TimeoutLine(hookTimeout) {
			t.Fatalf("holds = %+v, want one stop hold naming the timeout", hs)
		}
	})
}

func TestMergeInFlight(t *testing.T) {
	parallel(t)
	t.Run("MG-11_a_gate_timer_due_during_the_tasks_own_merge_reads_nothing", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		in, release := make(chan struct{}, 1), make(chan struct{})
		r.m.during = func() {
			in <- struct{}{}
			<-release
		}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(in)
		r.armGateTimer("a1")
		reads := r.f.prReads()
		r.advance(time.Second)
		if got := r.f.prReads(); got != reads {
			t.Errorf("PR reads = %d, want %d: no gate turn while the merge is in flight", got, reads)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want gating while the merge runs", got)
		}
		close(release)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("MG-11_a_merged_read_during_the_own_merge_is_its_success_and_ends_post_merge_and_done", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		in, release := make(chan struct{}, 1), make(chan struct{})
		r.m.during = func() {
			r.f.mu.Lock()
			merged := greenPR()
			merged.State = forge.StateMerged
			r.f.prs = []forge.PR{merged}
			r.f.mu.Unlock()
			in <- struct{}{}
			<-release
		}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(in)
		r.armGateTimer("a1")
		r.advance(time.Second)
		close(release)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.lastDetail("a1"); got != MergedDetail+"#42" {
			t.Errorf("task detail = %q, want %q", got, MergedDetail+"#42")
		}
		if n := r.nt.sent(); len(n) != 0 {
			t.Errorf("notes = %+v, want none: the own merge is a success", n)
		}
	})

	t.Run("MG-11_a_merged_read_of_a_merge_fanind_did_not_make_asks_the_owner", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.ready("a1", prNumber)
		r.f.mu.Lock()
		merged := greenPR()
		merged.State = forge.StateMerged
		r.f.prs = []forge.PR{merged}
		r.f.mu.Unlock()
		r.armGateTimer("a1")
		r.advance(time.Second)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, "MERGED") {
			t.Errorf("task detail = %q, want the MERGED cause", got)
		}
		r.until(r.hasEvent("a1", model.EventNotified))
		if n := r.nt.sent(); len(n) != 1 || n[0].TaskID != "a1" || !strings.Contains(n[0].Text, "MERGED") {
			t.Errorf("notes = %+v, want one for a1 naming MERGED: the owner is asked, not silently blocked", n)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-11_a_record_failure_after_a_concurrent_transition_is_an_error_with_the_task_id", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.m.during = func() {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "moved by hand")
			})
		}
		r.start()
		run := r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(func() bool { return strings.Contains(r.logs.String(), "step failed") })
		var line string
		for _, l := range strings.Split(r.logs.String(), "\n") {
			if strings.Contains(l, "step failed") {
				line = l
			}
		}
		for _, want := range []string{"task_id=a1", "run_id=" + string(run.ID), "record the merge of a1"} {
			if !strings.Contains(line, want) {
				t.Errorf("failure line lacks %q: %s", want, line)
			}
		}
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want needs_owner as the concurrent transition left it", got)
		}
	})
}

// blockedAfterPR reports a1's PR with pending checks, then ends that run for a second one that reported blocked: the
// newest result of the gating task names no PR.
func (r *mergeRig) blockedAfterPR() model.Run {
	r.t.Helper()
	r.f.answer(pendingPR())
	first := r.startPR("a1", "")
	r.report(first, donePR)
	r.until(func() bool { return r.loopOf("a1").Gate != nil })
	return r.blockedNext(first)
}

// blockedNext ends run first of a gating task and leaves its successor reported as blocked.
func (r *mergeRig) blockedNext(first model.Run) model.Run {
	r.t.Helper()
	next := model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, Slot: first.Slot, Branch: first.Branch, Token: "t2",
		State: model.RunWorking, Worker: first.Worker}
	var err error
	r.onLoop(func(ctx context.Context) {
		err = r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, first.ID, model.RunRolledOver, ""); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, next); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, next.ID, blockedOutside)
		})
		r.s.watch(ctx, projAlpha, next)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	r.until(r.runIn(next.ID, model.RunReported))
	r.noBackground()
	if got := r.task("a1").State; got != model.TaskGating {
		r.t.Fatalf("a1 = %s, want %s", got, model.TaskGating)
	}
	return r.run(next.ID)
}

// blockedOutside is the report of a worker whose check is red for a cause outside its diff.
var blockedOutside = model.Result{Kind: model.ResultBlocked, Reason: model.ReasonVerifyRedOutsideDiff,
	Test: "internal/sched/other_test.go", Text: "red outside the diff"}

// see SCENARIOS MG-40
func TestMergeAfterBlockedReport(t *testing.T) {
	parallel(t)
	merges := []string{merged42, hooked42}
	gateCfg := func() config.Config {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		return cfg
	}

	t.Run("MG-40_a_green_PR_of_an_earlier_run_merges_once_after_a_second_gate_read", func(t *testing.T) {
		r := prRig(t, gateCfg())
		var reads atomic.Int64
		r.m.during = func() { reads.Store(int64(r.f.prReads())) }
		r.start()
		r.blockedAfterPR()
		r.f.answer(greenPR())
		before := int64(r.f.prReads())
		r.armGateTimer("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if got := reads.Load() - before; got != 2 {
			t.Errorf("PR reads before the merge = %d, want 2: the gate and the re-gate under the lock", got)
		}
	})

	t.Run("MG-40_the_owners_go_merges_and_opens_no_second_question", func(t *testing.T) {
		cfg := gateCfg()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		r := prRig(t, cfg)
		r.withOwner()
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		r.blockedNext(r.readyPR())
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		if err := r.sessionGo(t.Context(), "a1"); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		r.advance(2 * stallLimit)
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
			t.Errorf("questions asked = %q, want only the first", got)
		}
	})

	t.Run("MG-40_a_gating_task_without_a_PR_in_any_run_is_an_error_and_merges_nothing", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunResult(ctx, run.ID, blockedOutside); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskGating, GatingDetail)
		})
		r.quiet()
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.startMerge(ctx, r.alpha(), "a1", false) })
		if !errors.Is(err, ErrNoMergePR) {
			t.Errorf("startMerge = %v, want %v", err, ErrNoMergePR)
		}
		if n := strings.Count(r.logs.String(), NoMergePRLog); n != 1 {
			t.Errorf("warnings = %d, want one", n)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("MG-40_the_error_names_the_newest_result", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{Merger: unitMerger{}})
		cases := []struct {
			name string
			runs []model.Run
			want string
		}{
			{"no_run", nil, "newest result " + noResultKind},
			{"no_result", []model.Run{{ID: "r1"}}, "newest result " + noResultKind},
			{"other_result", []model.Run{{ID: "r1", Result: &model.Result{Kind: model.ResultPushed}}},
				"newest result " + string(model.ResultPushed)},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				err := q.noMergePR(t.Context(), config.Project{Name: projAlpha}, "a1", c.runs)
				if !errors.Is(err, ErrNoMergePR) || !strings.Contains(err.Error(), c.want) {
					t.Errorf("noMergePR = %v, want %v with %q", err, ErrNoMergePR, c.want)
				}
			})
		}
	})

	t.Run("MG-40_a_red_second_read_merges_nothing_and_sends_the_worker_back", func(t *testing.T) {
		r := prRig(t, gateCfg())
		r.start()
		run := r.blockedAfterPR()
		r.f.answer(greenPR(), redPR())
		r.armGateTimer("a1")
		r.until(r.taskIn("a1", model.TaskRunning))
		r.until(func() bool { return len(r.rt.sent(run.Worker.Agent)) > 0 })
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want %s", got, model.RunWorking)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})
}
