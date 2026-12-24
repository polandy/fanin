package verify

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	cmdLint  = "make lint"
	cmdTest  = "make test"
	inScope  = "internal/a/x.go\x00"
	dirtyNow = " M gen.go\n"
	baseMain = "main"
	exitTwo  = "exit 2"
)

var (
	headA = strings.Repeat("a", 40)
	headB = strings.Repeat("b", 40)
	baseA = strings.Repeat("c", 40)
	baseB = strings.Repeat("d", 40)
	// Fingerprints as sha256sum prints them: of the tracked files, and of the ignored files before and after a change.
	filesA   = strings.Repeat("1", 64) + "  -\n"
	filesB   = strings.Repeat("2", 64) + "  -\n"
	ignoredA = strings.Repeat("3", 64) + "  -\n"
	ignoredB = strings.Repeat("4", 64) + "  -\n"
)

// treeRunner is a worktree at a head: it answers the git reads of a verify call and records the steps that ran.
type treeRunner struct {
	mu                 sync.Mutex
	head, base, status string
	files, ignored     string
	headErr            error
	hidden             string // untracked files git lists only when the call asks for them
	changed            string
	ran                []string
	diffs              int
	exit               map[string]int
	// onStep runs under the lock when a step starts, so a test moves the tree while the step runs.
	onStep func(r *treeRunner, step string)
	// started, when set, gets each step, which then runs until release or until its context ends (killed).
	started chan string
	release chan runtime.Result
	killed  chan struct{}
}

func newTree() *treeRunner {
	return &treeRunner{head: headA, base: baseA, files: filesA, ignored: ignoredA, changed: inScope, exit: map[string]int{}}
}

// gated makes each step wait for the test.
func (r *treeRunner) gated() *treeRunner {
	r.started, r.release, r.killed = make(chan string, 4), make(chan runtime.Result), make(chan struct{}, 4)
	return r
}

func (r *treeRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if cmd.Argv[0] == gitProgram {
		return r.git(cmd.Argv[1:])
	}
	step := cmd.Argv[len(cmd.Argv)-1]
	r.mu.Lock()
	if print, ok := map[string]string{trackedPrint: r.files, ignoredPrint: r.ignored}[step]; ok {
		r.mu.Unlock()
		if print == "" {
			return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 1}
		}
		return runtime.Result{Stdout: []byte(print)}, nil
	}
	r.ran = append(r.ran, step)
	if r.onStep != nil {
		r.onStep(r, step)
	}
	code, started := r.exit[step], r.started
	r.mu.Unlock()
	if started != nil {
		started <- step
		select {
		case res := <-r.release:
			return res, nil
		case <-ctx.Done():
			r.killed <- struct{}{}
			return runtime.Result{}, ctx.Err()
		}
	}
	if code != 0 {
		return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: code}
	}
	return runtime.Result{}, nil
}

func (r *treeRunner) git(argv []string) (runtime.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := func(s string) (runtime.Result, error) { return runtime.Result{Stdout: []byte(s)}, nil }
	switch {
	case slices.Equal(argv, []string{gitRevParse, "HEAD"}):
		if r.headErr != nil {
			return runtime.Result{}, r.headErr
		}
		return out(r.head + "\n")
	case argv[0] == gitRevParse:
		if r.base == "" {
			return runtime.Result{}, &runtime.ExitError{Argv: argv, Code: 128}
		}
		return out(r.base + "\n")
	case argv[0] == statusCmd[1] && slices.Contains(argv, "--untracked-files=normal"):
		return out(r.status + r.hidden)
	case argv[0] == "status":
		return out(r.status)
	case slices.Contains(argv, "--name-only"):
		r.diffs++
		return out(r.changed)
	}
	return out("")
}

func (r *treeRunner) steps() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ran)
}

func (r *treeRunner) set(change func(r *treeRunner)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(r)
}

func reuseProject(steps ...config.VerifyStep) config.Project {
	p := project(projAlpha, config.HostLocal, steps...)
	p.Base = baseMain
	return p
}

// reuseService verifies alpha's lint and heavy test in r's tree and remembers the steps that passed.
func reuseService(t *testing.T, r runtime.Runner, clk clock.Clock) *Service {
	t.Helper()
	s := newService(t, r, clk, scopedRuns("internal/a/"), reuseProject(lint, unit))
	s.d.Passed = NewPassed()
	return s
}

func mustPass(t *testing.T, s *Service) {
	t.Helper()
	got, err := s.Run(context.Background(), "r1", testToken)
	want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass, Passed: []string{stepLint, stepTest}}
	if diff := cmp.Diff(want, got); err != nil || diff != "" {
		t.Fatalf("Run = %v, result (-want +got):\n%s", err, diff)
	}
}

func wantSteps(t *testing.T, r *treeRunner, want ...string) {
	t.Helper()
	if diff := cmp.Diff(want, r.steps()); diff != "" {
		t.Errorf("steps that ran (-want +got):\n%s", diff)
	}
}

// TestVerifyReuse covers SCENARIOS AW-68: a step that passed on a clean commit is not run again for that commit,
// whoever asks; any other tree, an unreadable one and every check besides the steps run as before.
func TestVerifyReuse(t *testing.T) {
	ctx := context.Background()
	manual := func() clock.Clock { return clock.NewManual(time.Time{}) }
	t.Run("AW-68_a_second_call_on_the_same_commit_runs_no_step_but_the_scope_check", func(t *testing.T) {
		r := newTree()
		s := reuseService(t, r, manual())
		mustPass(t, s)
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest)
		if r.diffs != 2 {
			t.Errorf("the scope check ran %d times, want once per call", r.diffs)
		}
		if release, err := s.d.Leases.Take(ctx, manual(), config.HostLocal, "x", 0); err != nil {
			t.Errorf("the host lease is not free after two calls: %v", err)
		} else {
			release()
		}
	})
	t.Run("AW-68_a_path_outside_the_scope_is_refused_after_a_stored_pass", func(t *testing.T) {
		r := newTree()
		s := reuseService(t, r, manual())
		mustPass(t, s)
		r.set(func(r *treeRunner) { r.changed = inScope + "docs/y.md\x00" })
		got, err := s.Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || got.Step != StepScope {
			t.Errorf("Run = %+v, %v; want fail at step %s", got, err, StepScope)
		}
		wantSteps(t, r, cmdLint, cmdTest)
	})
	both := []string{cmdLint, cmdTest}
	for _, tc := range []struct {
		name   string
		change func(s *Service, r *treeRunner)
		again  []string
	}{
		{"a_new_head", func(_ *Service, r *treeRunner) { r.head = headB }, both},
		{"a_new_commit_of_the_base_branch", func(_ *Service, r *treeRunner) { r.base = baseB }, both},
		{"an_uncommitted_change", func(_ *Service, r *treeRunner) { r.status = dirtyNow }, both},
		{"an_untracked_file", func(_ *Service, r *treeRunner) { r.status = "?? new.go\n" }, both},
		{"an_untracked_file_a_git_setting_hides", func(_ *Service, r *treeRunner) { r.hidden = "?? new.go\n" }, both},
		{"an_unreadable_base", func(_ *Service, r *treeRunner) { r.base = "" }, both},
		{"unreadable_tracked_files", func(_ *Service, r *treeRunner) { r.files = "" }, both},
		{"unreadable_ignored_files", func(_ *Service, r *treeRunner) { r.ignored = "" }, both},
		{"a_fingerprint_command_that_failed_in_part", func(_ *Service, r *treeRunner) { r.ignored = "x\n" + ignoredA }, both},
		{"an_ignored_file_that_is_gone_or_changed", func(_ *Service, r *treeRunner) { r.ignored = ignoredB }, both},
		{"an_unreadable_head", func(_ *Service, r *treeRunner) { r.headErr = errors.New("not a git repository") }, both},
		{"another_worktree", func(s *Service, _ *treeRunner) {
			s.d.Tree = func(context.Context, config.Project, model.Task, string) (string, bool, error) {
				return "/work/alpha-8-other", true, nil
			}
		}, both},
		{"a_changed_step_command", func(s *Service, _ *treeRunner) {
			s.d.Config = config.Config{Projects: []config.Project{reuseProject(lint,
				config.VerifyStep{Name: stepTest, Run: "make test-all", Heavy: true})}}
		}, []string{"make test-all"}},
	} {
		t.Run("AW-68_"+tc.name+"_runs_the_steps_again", func(t *testing.T) {
			r := newTree()
			s := reuseService(t, r, manual())
			mustPass(t, s)
			r.mu.Lock()
			tc.change(s, r)
			r.mu.Unlock()
			mustPass(t, s)
			wantSteps(t, r, slices.Concat(both, tc.again)...)
		})
	}
	t.Run("AW-68_a_step_that_changes_the_tree_stores_no_pass", func(t *testing.T) {
		r := newTree()
		r.onStep = func(r *treeRunner, step string) {
			if step == cmdLint {
				r.status = dirtyNow
			}
		}
		s := reuseService(t, r, manual())
		mustPass(t, s)
		r.set(func(r *treeRunner) { r.onStep, r.status = nil, "" })
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest, cmdLint, cmdTest)
	})
	t.Run("AW-68_a_head_that_moves_while_a_step_runs_stores_no_pass", func(t *testing.T) {
		r := newTree()
		r.onStep = func(r *treeRunner, step string) {
			if step == cmdTest {
				r.head = headB
			}
		}
		s := reuseService(t, r, manual())
		mustPass(t, s)
		r.set(func(r *treeRunner) { r.onStep, r.head = nil, headA })
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest, cmdTest)
		r.set(func(r *treeRunner) { r.head = headB })
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest, cmdTest, cmdLint, cmdTest)
	})
	t.Run("AW-68_a_tracked_file_changed_and_put_back_during_a_step_stores_no_pass", func(t *testing.T) {
		r := newTree()
		r.onStep = func(r *treeRunner, step string) {
			if step == cmdTest {
				r.files = filesB // the tree is clean again, but a tracked file was written meanwhile
			}
		}
		s := reuseService(t, r, manual())
		mustPass(t, s)
		r.set(func(r *treeRunner) { r.onStep = nil })
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest, cmdTest)
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest, cmdTest)
	})
	t.Run("AW-68_a_step_that_writes_ignored_build_output_is_reused", func(t *testing.T) {
		r := newTree()
		r.onStep = func(r *treeRunner, step string) {
			if step == cmdTest {
				r.ignored = ignoredB
			}
		}
		s := reuseService(t, r, manual())
		mustPass(t, s)
		mustPass(t, s)
		// lint passed before the output was there, so it runs again; the heavy step that wrote it does not.
		wantSteps(t, r, cmdLint, cmdTest, cmdLint)
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest, cmdLint)
	})
	t.Run("AW-68_a_light_step_that_runs_again_and_writes_ignored_output_keeps_the_heavy_pass", func(t *testing.T) {
		r := newTree()
		n := 0
		r.onStep = func(r *treeRunner, _ string) {
			n++
			r.ignored = strings.Repeat(strconv.Itoa(n%10), 64) + "  -\n" // every step leaves new output
		}
		s := reuseService(t, r, manual())
		mustPass(t, s)
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest, cmdLint)
	})
	t.Run("AW-68_a_failed_step_is_run_again", func(t *testing.T) {
		r := newTree()
		r.exit[cmdTest] = 2
		s := reuseService(t, r, manual())
		for range 2 {
			got, err := s.Run(ctx, "r1", testToken)
			want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomeFail, Step: stepTest, Detail: exitTwo,
				Passed: []string{stepLint}}
			if diff := cmp.Diff(want, got); err != nil || diff != "" {
				t.Fatalf("Run = %v, result (-want +got):\n%s", err, diff)
			}
		}
		wantSteps(t, r, cmdLint, cmdTest, cmdTest)
	})
	t.Run("AW-68_a_head_that_moves_during_the_lease_wait_is_the_one_the_pass_is_stored_for", func(t *testing.T) {
		r := newTree()
		clk := &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 4)}
		s := reuseService(t, r, clk)
		release, err := s.d.Leases.Take(ctx, clk, config.HostLocal, "other", longWait)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := s.Run(ctx, "r1", testToken)
			done <- err
		}()
		<-clk.armed
		r.set(func(r *treeRunner) { r.head = headB })
		release()
		if err := <-done; err != nil {
			t.Fatalf("Run: %v", err)
		}
		mustPass(t, s)
		// lint passed on the old head and runs again; test passed on the new one and does not.
		wantSteps(t, r, cmdLint, cmdTest, cmdLint)
	})
	t.Run("AW-68_a_call_after_busy_repeats_no_light_step", func(t *testing.T) {
		r := newTree()
		clk := &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 4)}
		s := reuseService(t, r, clk)
		release, err := s.d.Leases.Take(ctx, clk, config.HostLocal, "other", longWait)
		if err != nil {
			t.Fatal(err)
		}
		type answer struct {
			res faninmcp.VerifyResult
			err error
		}
		done := make(chan answer, 1)
		go func() {
			res, err := s.Run(ctx, "r1", testToken)
			done <- answer{res, err}
		}()
		<-clk.armed
		clk.Advance(testTimeout)
		a := <-done
		want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomeBusy, Step: stepTest, Passed: []string{stepLint},
			Detail: "another heavy verify step holds host local; waited 10m0s, place 1 of 1 in the queue, kept for " +
				"10m0s: call fanin_verify again"}
		if diff := cmp.Diff(want, a.res); a.err != nil || diff != "" {
			t.Fatalf("Run = %v, result (-want +got):\n%s", a.err, diff)
		}
		release()
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest)
	})
}

// TestPassedStore covers SCENARIOS AW-68: the store keeps passes only, of one head per worktree, and is bounded.
func TestPassedStore(t *testing.T) {
	key := func(tree, head, step string) passKey {
		return passKey{project: projAlpha, host: config.HostLocal, tree: tree, head: head, base: baseA,
			ignored: ignoredA, step: step, run: "make " + step}
	}
	t.Run("AW-68_a_fail_drops_the_pass_of_its_key", func(t *testing.T) {
		p := NewPassed()
		p.add(key(testTree, headA, stepLint))
		p.add(key(testTree, headA, stepTest))
		p.drop(key(testTree, headA, stepLint))
		if p.has(key(testTree, headA, stepLint)) || !p.has(key(testTree, headA, stepTest)) {
			t.Error("drop removed the wrong pass")
		}
	})
	t.Run("AW-68_a_new_head_of_a_worktree_drops_the_passes_of_the_old_one", func(t *testing.T) {
		p := NewPassed()
		p.add(key(testTree, headA, stepLint))
		p.add(key("/work/other", headA, stepLint))
		p.add(key(testTree, headB, stepLint))
		if p.has(key(testTree, headA, stepLint)) {
			t.Error("the old head of the worktree is still stored")
		}
		if !p.has(key("/work/other", headA, stepLint)) || !p.has(key(testTree, headB, stepLint)) {
			t.Error("a pass of another worktree or of the new head is gone")
		}
	})
	t.Run("AW-68_a_pass_holds_for_one_state_of_the_ignored_files", func(t *testing.T) {
		p := NewPassed()
		was := key(testTree, headA, stepLint)
		now := was
		now.ignored = ignoredB
		p.add(was)
		p.add(now)
		if p.has(was) || !p.has(now) || p.size() != 1 {
			t.Errorf("after a second pass on other ignored files: old %t, new %t, size %d; want only the new one",
				p.has(was), p.has(now), p.size())
		}
		p.drop(was)
		if p.size() != 0 {
			t.Error("a fail on other ignored files left the pass of the step")
		}
	})
	t.Run("AW-68_the_store_is_bounded_oldest_first", func(t *testing.T) {
		p := NewPassed()
		for i := range PassedMax + 3 {
			p.add(key("/work/t"+strconv.Itoa(i), headA, stepLint))
		}
		if n := p.size(); n != PassedMax {
			t.Errorf("store holds %d passes, want %d", n, PassedMax)
		}
		if p.has(key("/work/t0", headA, stepLint)) || !p.has(key("/work/t"+strconv.Itoa(PassedMax+2), headA, stepLint)) {
			t.Error("the oldest pass stayed or the newest went")
		}
	})
}

// TestVerifyStepOutlivesItsCaller covers SCENARIOS AW-69: a step that runs is not killed when its caller hangs up;
// its pass is kept for the next call, and only fanind's stop cuts it.
func TestVerifyStepOutlivesItsCaller(t *testing.T) {
	ctx := context.Background()
	manual := func() clock.Clock { return clock.NewManual(time.Time{}) }
	start := func(ctx context.Context, s *Service) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := s.Run(ctx, "r1", testToken)
			done <- err
		}()
		return done
	}
	finish := func(t *testing.T, r *treeRunner) {
		t.Helper()
		select {
		case r.release <- runtime.Result{}:
		case <-r.killed:
			t.Fatal("the running step was killed")
		}
	}
	t.Run("AW-69_the_caller_leaves_and_the_heavy_step_ends_and_its_pass_is_kept", func(t *testing.T) {
		r := newTree().gated()
		s := reuseService(t, r, manual())
		cctx, cancel := context.WithCancel(ctx)
		done := start(cctx, s)
		<-r.started
		finish(t, r)
		if got := <-r.started; got != cmdTest {
			t.Fatalf("second step %q, want %s", got, cmdTest)
		}
		cancel()
		finish(t, r)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want context.Canceled", err)
		}
		r.set(func(r *treeRunner) { r.started = nil })
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest)
	})
	t.Run("AW-69_a_caller_that_left_starts_no_further_step", func(t *testing.T) {
		r := newTree().gated()
		s := reuseService(t, r, manual())
		cctx, cancel := context.WithCancel(ctx)
		done := start(cctx, s)
		<-r.started
		cancel()
		finish(t, r)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want context.Canceled", err)
		}
		wantSteps(t, r, cmdLint)
		r.set(func(r *treeRunner) { r.started = nil })
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdTest)
	})
	t.Run("AW-69_fanind_stopping_kills_the_running_step", func(t *testing.T) {
		r := newTree().gated()
		s := reuseService(t, r, manual())
		stop := make(chan struct{})
		s.d.Stop = stop
		done := start(ctx, s)
		<-r.started
		close(stop)
		<-r.killed
		if err := <-done; err == nil {
			t.Error("Run = nil, want the error of a cut step")
		}
		r.set(func(r *treeRunner) { r.started = nil })
		mustPass(t, s)
		wantSteps(t, r, cmdLint, cmdLint, cmdTest)
	})
}
