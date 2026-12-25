package verify

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	stepLint    = "lint"
	stepTest    = "test"
	projAlpha   = "alpha"
	testToken   = "run-secret"
	testTree    = "/work/alpha-7-fix"
	testTimeout = 10 * time.Minute
	otherHost   = "host-a"
)

var (
	lint     = config.VerifyStep{Name: stepLint, Run: "make lint"}
	unit     = config.VerifyStep{Name: stepTest, Run: "make test", Heavy: true}
	errStale = errors.New("not the current run")
)

// fakeRuns answers Current for the runs it holds and records every progress note.
type fakeRuns struct {
	mu    sync.Mutex
	runs  map[model.RunID]model.Task
	notes []string
	attrs []model.Attrs
	err   error
}

func (f *fakeRuns) Current(_ context.Context, id model.RunID, token string) (model.Run, model.Task, error) {
	if f.err != nil {
		return model.Run{}, model.Task{}, f.err
	}
	task, ok := f.runs[id]
	if !ok || token != testToken {
		return model.Run{}, model.Task{}, errStale
	}
	return model.Run{ID: id, TaskID: task.ID, Hint: "fix: " + string(id)}, task, nil
}

func (f *fakeRuns) ProgressAttrs(_ context.Context, id model.RunID, _, text string, attrs model.Attrs) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, string(id)+" "+text)
	f.attrs = append(f.attrs, attrs)
	return nil
}

// signalClock is a manual clock that tells the test each time a lease wait arms a timer.
type signalClock struct {
	*clock.Manual
	armed chan time.Duration
}

func (c *signalClock) After(d time.Duration) <-chan time.Time {
	ch := c.Manual.After(d)
	c.armed <- d
	return ch
}

// gateRunner runs each command until the test releases it; started receives the command's step text.
type gateRunner struct {
	started chan string
	release chan runtime.Result
}

func (g *gateRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	g.started <- cmd.Argv[len(cmd.Argv)-1]
	select {
	case res := <-g.release:
		return res, nil
	case <-ctx.Done():
		return runtime.Result{}, ctx.Err()
	}
}

func project(name, host string, steps ...config.VerifyStep) config.Project {
	return config.Project{Name: name, Host: host, Path: "/work/" + name, Verify: steps,
		VerifyTimeout: config.Duration(testTimeout)}
}

func newService(t *testing.T, r runtime.Runner, clk clock.Clock, runs *fakeRuns, ps ...config.Project) *Service {
	t.Helper()
	s, err := New(Deps{Config: config.Config{Projects: ps}, Runs: runs, Runner: r, Clock: clk, Leases: NewLeases(), OnHost: onHost,
		Hosts: func(string) (runtime.Runner, error) { return r, nil },
		Tree: func(_ context.Context, p config.Project, _ model.Task, _ string) (string, bool, error) {
			return testTree, p.WorkerKind != intake.KindOpencode, nil
		}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func runsOf(tasks map[model.RunID]string) *fakeRuns {
	f := &fakeRuns{runs: map[model.RunID]model.Task{}}
	for id, p := range tasks {
		f.runs[id] = model.Task{ID: model.TaskID(p + "-7"), Project: p}
	}
	return f
}

func sh(cmd string) []string { return []string{"sh", "-c", cmd} }

// TestVerify covers SCENARIOS AW-17, AW-18: the steps run in order in the run's worktree and the worker gets
// pass, or the failing or timed-out step with the end of its log.
func TestVerify(t *testing.T) {
	ctx := context.Background()
	t.Run("AW-17_every_step_passes", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make lint"), testutil.Reply{Stdout: "ok\n"})
		r.Expect(sh("make test"), testutil.Reply{Stdout: "PASS\n"})
		runs := runsOf(map[model.RunID]string{"r1": projAlpha})
		got, err := newService(t, r, clock.NewManual(time.Time{}), runs, project(projAlpha, config.HostLocal, lint,
			unit)).Run(ctx, "r1", testToken)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass, Passed: []string{stepLint, stepTest}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("result (-want +got):\n%s", diff)
		}
		for _, c := range r.Calls() {
			if c.Dir != testTree || c.Timeout != testTimeout || !strings.Contains(strings.Join(c.Env, " "),
				"FANIN_PROJECT=alpha") {
				t.Errorf("call %v in %q with timeout %s and env %v, want the worktree, %s and the project", c.Argv,
					c.Dir, c.Timeout, c.Env, testTimeout)
			}
		}
		wantNotes := []string{"r1 verify: lint", "r1 verify: test", "r1 verify: pass"}
		if diff := cmp.Diff(wantNotes, runs.notes); diff != "" {
			t.Errorf("progress notes (-want +got):\n%s", diff)
		}
	})
	t.Run("AW-17_failing_step_stops_with_its_log_tail", func(t *testing.T) {
		var out strings.Builder
		for i := range 200 {
			out.WriteString("line " + strings.Repeat("x", i%80) + "\n")
		}
		out.WriteString("FAIL internal/x TestY\n")
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make lint"), testutil.Reply{Stdout: out.String(), Stderr: "make: *** [lint] Error 2\n",
			ExitCode: 2})
		got, err := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
			project(projAlpha, config.HostLocal, lint, unit)).Run(ctx, "r1", testToken)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got.Outcome != faninmcp.OutcomeFail || got.Step != stepLint || got.Detail != "exit 2" || got.Passed != nil {
			t.Errorf("result %+v, want fail at lint with exit 2", got)
		}
		lines := strings.Split(got.Log, "\n")
		if len(got.Log) > faninmcp.VerifyLogBytes || len(lines) > faninmcp.VerifyLogLines ||
			!strings.HasSuffix(got.Log, "FAIL internal/x TestY\nmake: *** [lint] Error 2") {
			t.Errorf("log of %d bytes and %d lines ends %q, want the capped tail with stdout then stderr",
				len(got.Log), len(lines), got.Log[max(0, len(got.Log)-60):])
		}
	})
	t.Run("AW-18_step_past_the_timeout", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make lint"), testutil.Reply{})
		r.Expect(sh("make test"), testutil.Reply{Err: &runtime.TimeoutError{Argv: sh("make test"),
			Timeout: testTimeout}})
		got, err := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
			project(projAlpha, config.HostLocal, lint, unit)).Run(ctx, "r1", testToken)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomeTimeout, Passed: []string{stepLint}, Step: stepTest,
			Detail: "killed after 10m0s; set verify_timeout or make the step faster"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("result (-want +got):\n%s", diff)
		}
	})
	t.Run("AW-17_unrunnable_step_is_an_error_never_a_verdict", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make lint"), testutil.Reply{Err: errors.New("fork: resource unavailable")})
		_, err := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
			project(projAlpha, config.HostLocal, lint)).Run(ctx, "r1", testToken)
		if err == nil || !strings.Contains(err.Error(), "lint") {
			t.Errorf("Run = %v, want an error naming the step", err)
		}
	})
}

// TestVerifyRefusals covers SCENARIOS AW-20: no verify tier, no worktree or a stale run is refused before any
// command runs.
// TestVerifyProgressAttrs: every progress event of a verify run carries its step or outcome as attrs (SCENARIOS EA-13).
func TestVerifyProgressAttrs(t *testing.T) {
	t.Run("EA-13_every_progress_event_carries_verify_step_or_verify_outcome", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make lint"), testutil.Reply{Stdout: "ok\n"})
		r.Expect(sh("make test"), testutil.Reply{ExitCode: 1, Stdout: "FAIL\n"})
		runs := runsOf(map[model.RunID]string{"r1": projAlpha})
		if _, err := newService(t, r, clock.NewManual(time.Time{}), runs, project(projAlpha, config.HostLocal, lint,
			unit)).Run(context.Background(), "r1", testToken); err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := []model.Attrs{{model.AttrVerifyStep: stepLint}, {model.AttrVerifyStep: stepTest},
			{model.AttrVerifyOutcome: string(faninmcp.OutcomeFail)}}
		if diff := cmp.Diff(want, runs.attrs); diff != "" {
			t.Errorf("progress attrs (-want +got):\n%s", diff)
		}
	})
}

func TestVerifyRefusals(t *testing.T) {
	oc := project("beta", config.HostLocal, lint)
	oc.WorkerKind = intake.KindOpencode
	cases := []struct {
		name string
		run  model.RunID
		runs *fakeRuns
		want error
	}{
		{"AW-20_project_without_verify", "r1", runsOf(map[model.RunID]string{"r1": projAlpha}), ErrNotConfigured},
		{"AW-20_run_without_worktree", "r2", runsOf(map[model.RunID]string{"r2": "beta"}), ErrNoWorktree},
		{"AW-20_unknown_project", "r3", runsOf(map[model.RunID]string{"r3": "gamma"}), ErrNotConfigured},
		{"AW-20_stale_run", "r9", runsOf(nil), errStale},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			_, err := newService(t, r, clock.NewManual(time.Time{}), tc.runs, project(projAlpha, config.HostLocal),
				oc).Run(context.Background(), tc.run, testToken)
			if !errors.Is(err, tc.want) || len(r.Calls()) != 0 {
				t.Errorf("Run = %v after %d calls, want %v and no command", err, len(r.Calls()), tc.want)
			}
		})
	}
}

func TestVerifyFailsClosedOnAnUnreadableResolver(t *testing.T) {
	errBoom := errors.New("store gone")
	s := newService(t, testutil.NewRecordingRunner(t), clock.NewManual(time.Time{}),
		runsOf(map[model.RunID]string{"r1": projAlpha}), project(projAlpha, config.HostLocal, lint))
	s.d.Tree = func(context.Context, config.Project, model.Task, string) (string, bool, error) {
		return "", false, errBoom
	}
	if _, err := s.Run(context.Background(), "r1", testToken); !errors.Is(err, errBoom) {
		t.Errorf("Run = %v, want the resolver error", err)
	}
}

// TestVerifyLease covers SCENARIOS AW-19: a heavy step holds its host's lease, so a second heavy step on that
// host waits for it, and past verify_timeout answers busy; light steps and other hosts never wait.
func TestVerifyLease(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T, ps ...config.Project) (*Service, *gateRunner, *signalClock) {
		t.Helper()
		g := &gateRunner{started: make(chan string, 4), release: make(chan runtime.Result)}
		clk := &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 4)}
		runs := runsOf(map[model.RunID]string{"r1": projAlpha, "r2": "beta", "r3": "gamma"})
		return newService(t, g, clk, runs, ps...), g, clk
	}
	type answer struct {
		res faninmcp.VerifyResult
		err error
	}
	start := func(s *Service, id model.RunID) <-chan answer {
		done := make(chan answer, 1)
		go func() {
			res, err := s.Run(ctx, id, testToken)
			done <- answer{res, err}
		}()
		return done
	}
	heavy := []config.Project{project(projAlpha, config.HostLocal, unit), project("beta", config.HostLocal, unit),
		project("gamma", otherHost, unit)}
	t.Run("AW-19_second_heavy_step_waits_for_the_lease", func(t *testing.T) {
		s, g, clk := setup(t, heavy...)
		first := start(s, "r1")
		if got := <-g.started; got != "make test" {
			t.Fatalf("first step %q, want make test", got)
		}
		second := start(s, "r2")
		if d := <-clk.armed; d != testTimeout {
			t.Fatalf("lease wait armed for %s, want %s", d, testTimeout)
		}
		select {
		case got := <-g.started:
			t.Fatalf("second step %q started while the lease is held", got)
		default:
		}
		g.release <- runtime.Result{}
		if a := <-first; a.err != nil || a.res.Outcome != faninmcp.OutcomePass {
			t.Fatalf("first = %+v, want pass", a)
		}
		<-g.started
		g.release <- runtime.Result{}
		if a := <-second; a.err != nil || a.res.Outcome != faninmcp.OutcomePass {
			t.Errorf("second = %+v, want pass after the first released the lease", a)
		}
	})
	t.Run("AW-19_lease_wait_past_the_timeout_is_busy", func(t *testing.T) {
		s, g, clk := setup(t, heavy...)
		first := start(s, "r1")
		<-g.started
		second := start(s, "r2")
		<-clk.armed
		clk.Advance(testTimeout)
		a := <-second
		want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomeBusy, Step: stepTest,
			Detail: "another heavy verify step holds host local; waited 10m0s, place 1 of 1 in the queue, kept for " +
				"10m0s: call fanin_verify again"}
		if diff := cmp.Diff(want, a.res); a.err != nil || diff != "" {
			t.Errorf("second = %v, result (-want +got):\n%s", a.err, diff)
		}
		g.release <- runtime.Result{}
		<-first
	})
	t.Run("AW-19_other_host_and_light_steps_run_at_once", func(t *testing.T) {
		s, g, _ := setup(t, heavy[0], project("beta", config.HostLocal, lint), heavy[2])
		first := start(s, "r1")
		<-g.started
		light, other := start(s, "r2"), start(s, "r3")
		<-g.started
		<-g.started
		for range 3 {
			g.release <- runtime.Result{}
		}
		for _, ch := range []<-chan answer{first, light, other} {
			if a := <-ch; a.err != nil || a.res.Outcome != faninmcp.OutcomePass {
				t.Errorf("answer %+v, want pass", a)
			}
		}
	})
	t.Run("AW-19_canceled_wait_takes_no_lease", func(t *testing.T) {
		s, g, clk := setup(t, heavy...)
		first := start(s, "r1")
		<-g.started
		cctx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, err := s.Run(cctx, "r2", testToken)
			done <- err
		}()
		<-clk.armed
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("canceled wait = %v, want context.Canceled", err)
		}
		g.release <- runtime.Result{}
		<-first
	})
}

// TestVerifyGuardOnly covers SCENARIOS QL-41: a quality block without mirror keeps the verify steps.
func TestVerifyGuardOnly(t *testing.T) {
	t.Run("QL-41_guard_paths_keep_the_verify_steps", func(t *testing.T) {
		p := project(projAlpha, config.HostLocal, lint)
		p.Quality = &config.Quality{GuardPaths: []string{"Makefile"}}
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh(lint.Run), testutil.Reply{})
		got, err := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
			p).Run(context.Background(), "r1", testToken)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass, Passed: []string{lint.Name}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("result (-want +got):\n%s", diff)
		}
		r.Done()
	})
}

// TestVerifyMirror covers SCENARIOS QL-4 for the push hook and fanin_verify: a project with quality.mirror runs that
// one command as its verify tier; red or unrunnable is never a pass.
func TestVerifyMirror(t *testing.T) {
	ctx := context.Background()
	withMirror := func(steps ...config.VerifyStep) config.Project {
		p := project(projAlpha, config.HostLocal, steps...)
		p.Quality = &config.Quality{Mirror: "make ci"}
		return p
	}
	t.Run("QL-4_mirror_is_the_verify_tier", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make ci"), testutil.Reply{})
		got, err := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
			withMirror()).Run(ctx, "r1", testToken)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass, Passed: []string{StepMirror}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("result (-want +got):\n%s", diff)
		}
	})
	t.Run("QL-4_mirror_wins_over_steps", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make ci"), testutil.Reply{})
		if _, err := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
			withMirror(lint)).Run(ctx, "r1", testToken); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if n := len(r.Calls()); n != 1 {
			t.Errorf("%d commands ran, want only the mirror", n)
		}
	})
	t.Run("QL-4_red_mirror_fails", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make ci"), testutil.Reply{Stderr: "boom\n", ExitCode: 1})
		got, err := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
			withMirror()).Run(ctx, "r1", testToken)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got.Outcome != faninmcp.OutcomeFail || got.Step != StepMirror {
			t.Errorf("result %+v, want fail at the mirror", got)
		}
	})
	t.Run("QL-4_unrunnable_mirror_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make ci"), testutil.Reply{Err: errors.New("fork: resource unavailable")})
		_, err := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
			withMirror()).Run(ctx, "r1", testToken)
		if err == nil || !strings.Contains(err.Error(), StepMirror) {
			t.Errorf("Run = %v, want an error naming the mirror", err)
		}
	})
}

// scopeDiff is the git call that lists the branch's changed paths against its merge base with the base branch.
var scopeDiff = []string{"git", "diff", "--name-only", "--no-renames", "-z", "origin/main...HEAD"}

// scopePatch is the git call that reads the hunks of the paths outside the scope.
func scopePatch(paths ...string) []string {
	return slices.Concat([]string{"git", "diff", "--no-renames", "-U0", "origin/main...HEAD", "--"}, paths,
		scope.RegistryFiles())
}

const importPatch = "diff --git a/cmd/z.go b/cmd/z.go\n--- a/cmd/z.go\n+++ b/cmd/z.go\n@@ -3 +3 @@\n" +
	"-\t\"example.com/m/internal/old\"\n+\t\"example.com/m/internal/a\"\n"

func scopedService(t *testing.T, r runtime.Runner, runs *fakeRuns, steps ...config.VerifyStep) *Service {
	t.Helper()
	p := project(projAlpha, config.HostLocal, steps...)
	p.Base = "main"
	return newService(t, r, clock.NewManual(time.Time{}), runs, p)
}

func scopedRuns(paths ...string) *fakeRuns {
	runs := runsOf(map[model.RunID]string{"r1": projAlpha})
	task := runs.runs["r1"]
	task.AllowedPaths = paths
	runs.runs["r1"] = task
	return runs
}

// TestVerifyScopeGD10 covers SCENARIOS GD-10: the diff against the base is checked against allowed_paths before the
// verify steps; a path outside blocks with its name, and the scope is read again on each call.
func TestVerifyScopeGD10(t *testing.T) {
	ctx := context.Background()
	t.Run("GD-10_path_outside_fails_and_is_named_before_any_step", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "internal/a/x.go\x00docs/y.md\x00cmd/z.go\x00"})
		r.Expect(scopePatch("docs/y.md", "cmd/z.go"), testutil.Reply{})
		got, err := scopedService(t, r, scopedRuns("internal/a/"), lint).Run(ctx, "r1", testToken)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got.Outcome != faninmcp.OutcomeFail || got.Step != StepScope {
			t.Fatalf("result = %+v, want fail at step %s", got, StepScope)
		}
		for _, want := range []string{"docs/y.md", "cmd/z.go", "needs_decision", "widen_paths", "Revert"} {
			if !strings.Contains(got.Text(), want) {
				t.Errorf("text %q lacks %q", got.Text(), want)
			}
		}
		if strings.Contains(got.Text(), "internal/a/x.go") {
			t.Errorf("text %q names a path inside the scope", got.Text())
		}
		if n := len(r.Calls()); n != 2 {
			t.Errorf("%d commands ran, want only the two diffs", n)
		}
	})
	t.Run("SC-18_import_follow_up_is_inside_the_scope", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "internal/a/x.go\x00cmd/z.go\x00"})
		r.Expect(scopePatch("cmd/z.go"), testutil.Reply{Stdout: importPatch})
		r.Expect(sh("make lint"), testutil.Reply{})
		got, err := scopedService(t, r, scopedRuns("internal/a/", "internal/old/"), lint).Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
	})
	t.Run("SC-21_test_sibling_is_inside_and_a_non_sibling_test_is_not", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "cmd/z.go\x00cmd/z_test.go\x00"})
		r.Expect(scopePatch("cmd/z_test.go"), testutil.Reply{})
		r.Expect(sh("make lint"), testutil.Reply{})
		got, err := scopedService(t, r, scopedRuns("cmd/z.go"), lint).Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
		r = testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "cmd/z.go\x00cmd/other_test.go\x00.github/workflows/ci_test.go\x00"})
		r.Expect(scopePatch("cmd/other_test.go", ".github/workflows/ci_test.go"), testutil.Reply{})
		got, err = scopedService(t, r, scopedRuns("cmd/z.go"), lint).Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || !strings.Contains(got.Text(), "cmd/other_test.go") ||
			!strings.Contains(got.Text(), ".github/workflows/ci_test.go") || strings.Contains(got.Text(), "cmd/z_test.go") {
			t.Fatalf("Run = %+v, %v, want fail naming both outside tests", got, err)
		}
	})
	t.Run("SC-18_unreadable_patch_diff_is_an_error_not_a_verdict", func(t *testing.T) {
		for name, reply := range map[string]testutil.Reply{
			"git fails":      {Stderr: "fatal: bad revision", ExitCode: 128},
			"no diff header": {Stdout: "garbage\n"},
		} {
			t.Run(name, func(t *testing.T) {
				r := testutil.NewRecordingRunner(t)
				r.Expect(scopeDiff, testutil.Reply{Stdout: "internal/a/x.go\x00cmd/z.go\x00"})
				r.Expect(scopePatch("cmd/z.go"), reply)
				got, err := scopedService(t, r, scopedRuns("internal/a/"), lint).Run(ctx, "r1", testToken)
				if err == nil {
					t.Fatalf("Run = %+v, want an error", got)
				}
			})
		}
	})
	t.Run("GD-10_widened_scope_lets_the_same_diff_through", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "internal/a/x.go\x00docs/y.md\x00"})
		r.Expect(scopePatch("docs/y.md"), testutil.Reply{})
		r.Expect(scopeDiff, testutil.Reply{Stdout: "internal/a/x.go\x00docs/y.md\x00"})
		r.Expect(sh("make lint"), testutil.Reply{})
		runs := scopedRuns("internal/a/")
		s := scopedService(t, r, runs, lint)
		if got, _ := s.Run(ctx, "r1", testToken); got.Outcome != faninmcp.OutcomeFail {
			t.Fatalf("first run = %+v, want fail", got)
		}
		task := runs.runs["r1"]
		task.AllowedPaths = []string{"internal/a/", "docs/"}
		runs.runs["r1"] = task
		got, err := s.Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("second run = %+v, %v, want pass", got, err)
		}
	})
	t.Run("GD-10_no_allowed_paths_runs_no_diff", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make lint"), testutil.Reply{})
		got, err := scopedService(t, r, scopedRuns(), lint).Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass || len(r.Calls()) != 1 {
			t.Fatalf("Run = %+v, %v after %d calls, want pass after the lint step only", got, err, len(r.Calls()))
		}
	})
	t.Run("GD-10_project_without_steps_is_still_scope_checked", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "docs/y.md\x00"})
		r.Expect(scopePatch("docs/y.md"), testutil.Reply{})
		got, err := scopedService(t, r, scopedRuns("cmd/")).Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail {
			t.Fatalf("Run = %+v, %v, want fail", got, err)
		}
	})
	t.Run("GD-10_unreadable_diff_is_an_error_not_a_verdict", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stderr: "fatal: bad revision", ExitCode: 128})
		_, err := scopedService(t, r, scopedRuns("cmd/"), lint).Run(ctx, "r1", testToken)
		if err == nil {
			t.Fatal("Run succeeded on an unreadable diff, want an error")
		}
	})
}

// TestScopeFixtureGD10 pins that the guard decides on a table of globs exactly as scope.Outside does for the gate.
func TestScopeFixtureGD10(t *testing.T) {
	cases := []struct {
		name  string
		paths []string
		files []string
	}{
		{"dir", []string{"internal/scope/"}, []string{"internal/scope/a.go", "internal/scopes/c.go"}},
		{"star", []string{"cmd/*.go"}, []string{"cmd/a.go", "cmd/x/b.go"}},
		{"double star", []string{"internal/**/*_test.go"}, []string{"internal/a_test.go", "internal/x/c.go"}},
		{"rename and delete count by both paths", []string{"new/"}, []string{"old/a.go", "new/a.go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			r.Expect(scopeDiff, testutil.Reply{Stdout: strings.Join(tc.files, "\x00") + "\x00"})
			if out := scope.Outside(tc.paths, tc.files); len(out) > 0 {
				r.Expect(scopePatch(out...), testutil.Reply{})
			}
			got, err := scopedService(t, r, scopedRuns(tc.paths...)).Run(context.Background(), "r1", testToken)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			want := scope.Outside(tc.paths, tc.files)
			for _, f := range tc.files {
				if named := strings.Contains(got.Log, f); named != slices.Contains(want, f) {
					t.Errorf("%s named = %v, gate outside = %v", f, named, want)
				}
			}
		})
	}
}

// TestVerifyScopeSharedSC34: the push guard lets a tightened shared path through and refuses a loosened one
// (SCENARIOS SC-34, SC-35).
func TestVerifyScopeSharedSC34(t *testing.T) {
	const shared = "quality/baseline.json"
	diff := func(from, to string) string {
		return "diff --git a/" + shared + " b/" + shared + "\n--- a/" + shared + "\n+++ b/" + shared + "\n@@ -2 +2 @@\n" +
			"-  \"scenario_open\": " + from + ",\n+  \"scenario_open\": " + to + ",\n"
	}
	service := func(t *testing.T, r runtime.Runner) *Service {
		p := project(projAlpha, config.HostLocal, lint)
		p.Base, p.ScopeSharedPaths = "main", []string{shared}
		return newService(t, r, clock.NewManual(time.Time{}), scopedRuns("internal/a/"), p)
	}
	t.Run("SC-34_tightened_shared_path_passes", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "internal/a/x.go\x00" + shared + "\x00"})
		r.Expect(scopePatch(shared), testutil.Reply{Stdout: diff("116", "115")})
		r.Expect(sh("make lint"), testutil.Reply{})
		got, err := service(t, r).Run(context.Background(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
	})
	t.Run("SC-35_loosened_shared_path_fails", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "internal/a/x.go\x00" + shared + "\x00"})
		r.Expect(scopePatch(shared), testutil.Reply{Stdout: diff("116", "117")})
		got, err := service(t, r).Run(context.Background(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || !strings.Contains(got.Text(), shared) {
			t.Fatalf("Run = %+v, %v, want fail naming %s", got, err, shared)
		}
	})
}

// see SCENARIOS SP-39
func TestStepsRunInTheRunsTempDir(t *testing.T) {
	const run = model.RunID("alpha-7-run-1")
	p := project("alpha", "nuc", config.VerifyStep{Name: "lint", Run: "make lint"})
	runs := runsOf(map[model.RunID]string{run: "alpha"})

	t.Run("SP-39_a_step_gets_the_sub-directory_on_the_projects_host", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make lint"), testutil.Reply{})
		s := newService(t, r, clock.NewManual(time.Unix(0, 0)), runs, p)
		s.d.Temp = func(_ context.Context, host string, id model.RunID) (string, error) {
			return "/" + host + "/" + string(id) + "/verify", nil
		}
		if _, err := s.Run(t.Context(), run, testToken); err != nil {
			t.Fatal(err)
		}
		want := []string{hook.EnvProject + "=alpha", "TMPDIR=/nuc/alpha-7-run-1/verify"}
		if diff := cmp.Diff(want, r.Calls()[0].Env); diff != "" {
			t.Errorf("step env (-want +got):\n%s", diff)
		}
	})

	t.Run("SP-39_a_directory_that_cannot_be_made_runs_no_step", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		s := newService(t, r, clock.NewManual(time.Unix(0, 0)), runs, p)
		s.d.Temp = func(context.Context, string, model.RunID) (string, error) { return "", errors.New("make /nuc/x: full") }
		if _, err := s.Run(t.Context(), run, testToken); err == nil || !strings.Contains(err.Error(), "/nuc/x") {
			t.Errorf("Run = %v, want an error with the path", err)
		}
		if calls := r.Calls(); len(calls) != 0 {
			t.Errorf("calls = %v, want none", calls)
		}
	})
}

const (
	adrSeries = `adr/(\d{4})-`
	adrOld    = "docs/dev/adr/0027-x.md"
	adrNew    = "docs/dev/adr/0028-x.md"
)

var (
	// renameDiff is the git call that lists the branch's changes with git's renames at its default similarity.
	renameDiff = []string{"git", "diff", "-M", "--name-status", "-z", "origin/main...HEAD"}
	// headLookup is the git call that looks the old file up in the tree of the judged head.
	headLookup = []string{"git", "ls-tree", "-z", "--name-only", gitHead, "--", adrOld}
	addedADR   = "diff --git a/" + adrNew + " b/" + adrNew + "\nnew file mode 100644\nindex 0..1\n--- /dev/null\n+++ b/" +
		adrNew + "\n@@ -0,0 +1 @@\n+# 0028\n"
	errClosed = errors.New("store closed")
	// addedAndDeleted lists the renumber as an added and a deleted file, too different for a git rename.
	addedAndDeleted = testutil.Reply{Stdout: "A\x00" + adrNew + "\x00D\x00" + adrOld + "\x00"}
)

// fakeReservations holds the numbers of every task, or fails with err.
type fakeReservations struct {
	held map[string][]int
	err  error
}

func (f fakeReservations) Reservations(context.Context, model.TaskID) (map[string][]int, error) {
	return f.held, f.err
}

// reserveService is scopedService of a project with reserve_numbers whose tasks hold res.
func reserveService(t *testing.T, r runtime.Runner, res fakeReservations, series ...string) *Service {
	t.Helper()
	p := project(projAlpha, config.HostLocal, lint)
	p.Base, p.ReserveNumbers, p.ClashSeries = "main", true, series
	s := newService(t, r, clock.NewManual(time.Time{}), scopedRuns(adrOld), p)
	s.d.Reservations = res
	return s
}

// renumberRunner answers the scope diffs of a branch that renamed adrOld to adrNew.
func renumberRunner(t *testing.T, renames testutil.Reply) *testutil.RecordingRunner {
	r := testutil.NewRecordingRunner(t)
	r.Expect(scopeDiff, testutil.Reply{Stdout: adrOld + "\x00" + adrNew + "\x00"})
	r.Expect(scopePatch(adrNew), testutil.Reply{Stdout: addedADR})
	r.Expect(renameDiff, renames)
	return r
}

// see SCENARIOS CH-102
func TestVerifyScopeRenumberedCH102(t *testing.T) {
	renamed := testutil.Reply{Stdout: "R096\x00" + adrOld + "\x00" + adrNew + "\x00"}
	t.Run("CH-102_rename_to_the_reserved_number_passes", func(t *testing.T) {
		r := renumberRunner(t, renamed)
		r.Expect(headLookup, testutil.Reply{})
		r.Expect(sh("make lint"), testutil.Reply{})
		got, err := reserveService(t, r, fakeReservations{held: map[string][]int{adrSeries: {28}}}).Run(
			context.Background(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
	})
	t.Run("CH-102_added_while_the_branch_deletes_the_old_file_passes", func(t *testing.T) {
		r := renumberRunner(t, addedAndDeleted)
		r.Expect(headLookup, testutil.Reply{})
		r.Expect(sh("make lint"), testutil.Reply{})
		got, err := reserveService(t, r, fakeReservations{held: map[string][]int{adrSeries: {28}}}).Run(
			context.Background(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
	})
	t.Run("CH-102_without_reserve_numbers_no_rename_is_read", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: adrNew + "\x00"})
		r.Expect(scopePatch(adrNew), testutil.Reply{Stdout: addedADR})
		s := reserveService(t, r, fakeReservations{held: map[string][]int{adrSeries: {28}}})
		s.d.Reservations = nil
		got, err := s.Run(context.Background(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || !strings.Contains(got.Log, adrNew) {
			t.Fatalf("Run = %+v, %v, want fail naming %s", got, err, adrNew)
		}
	})
	t.Run("CH-102_no_series_file_outside_reads_no_rename", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: "cmd/z.go\x00"})
		r.Expect(scopePatch("cmd/z.go"), testutil.Reply{})
		got, err := reserveService(t, r, fakeReservations{err: errClosed}).Run(context.Background(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail {
			t.Fatalf("Run = %+v, %v, want fail", got, err)
		}
	})
}

// see SCENARIOS CH-104
func TestVerifyScopeRenumberedCH104(t *testing.T) {
	held := fakeReservations{held: map[string][]int{adrSeries: {28}}}
	// Without a deletion or a rename in the diff the old file is not gone, whatever the base ref or the head tree holds.
	for _, name := range []string{"CH-104_B_main_deleted_the_old_file_after_the_branch_point",
		"CH-104_B_a_stale_base_ref_lacks_the_old_file", "CH-104_B_an_old_file_that_never_existed"} {
		t.Run(name, func(t *testing.T) {
			r := renumberRunner(t, testutil.Reply{Stdout: "A\x00" + adrNew + "\x00"})
			got, err := reserveService(t, r, held).Run(context.Background(), "r1", testToken)
			if err != nil || got.Outcome != faninmcp.OutcomeFail || !strings.Contains(got.Log, adrNew) {
				t.Fatalf("Run = %+v, %v, want fail naming %s", got, err, adrNew)
			}
		})
	}
	t.Run("CH-104_B_the_head_tree_still_has_the_old_file", func(t *testing.T) {
		r := renumberRunner(t, addedAndDeleted)
		r.Expect(headLookup, testutil.Reply{Stdout: adrOld + "\x00"})
		got, err := reserveService(t, r, held).Run(context.Background(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || !strings.Contains(got.Log, adrNew) {
			t.Fatalf("Run = %+v, %v, want fail naming %s", got, err, adrNew)
		}
	})
	t.Run("CH-104_A_a_rename_with_another_slug", func(t *testing.T) {
		const other = "docs/dev/adr/0028-y.md"
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: adrOld + "\x00" + other + "\x00"})
		r.Expect(scopePatch(other), testutil.Reply{})
		r.Expect(renameDiff, testutil.Reply{Stdout: "R090\x00" + adrOld + "\x00" + other + "\x00"})
		got, err := reserveService(t, r, held).Run(context.Background(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || !strings.Contains(got.Log, other) {
			t.Fatalf("Run = %+v, %v, want fail naming %s", got, err, other)
		}
	})
}

// globGit answers the scope diffs of a branch that renamed the file old to target; every other command passes empty,
// so the head tree lacks old.
type globGit struct{ old, target string }

func (g globGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	switch {
	case slices.Equal(cmd.Argv, scopeDiff):
		return runtime.Result{Stdout: []byte(g.old + "\x00" + g.target + "\x00")}, nil
	case slices.Equal(cmd.Argv, renameDiff):
		return runtime.Result{Stdout: []byte("R100\x00" + g.old + "\x00" + g.target + "\x00")}, nil
	}
	return runtime.Result{}, nil
}

// see SCENARIOS CH-104
func TestVerifyScopeRenumberedGlobCH104(t *testing.T) {
	const series = `migrations/(\d{4})_`
	for _, tc := range []struct{ name, old, target string }{
		{"CH-104_A_a_bracket_glob_entry_is_no_literal_source", "migrations/0027_[ab].sql", "migrations/0028_[ab].sql"},
		{"CH-104_A_a_star_glob_entry_is_no_literal_source", "migrations/0027_*.sql", "migrations/0028_*.sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := project(projAlpha, config.HostLocal, lint)
			p.Base, p.ReserveNumbers = "main", true
			s := newService(t, globGit{tc.old, tc.target}, clock.NewManual(time.Time{}), scopedRuns(tc.old), p)
			s.d.Reservations = fakeReservations{held: map[string][]int{series: {28}}}
			got, err := s.Run(context.Background(), "r1", testToken)
			if err != nil || got.Outcome != faninmcp.OutcomeFail || !strings.Contains(got.Log, tc.target) {
				t.Fatalf("Run = %+v, %v, want fail naming %s", got, err, tc.target)
			}
		})
	}
}

// see SCENARIOS CH-103
func TestVerifyScopeRenumberedCH103(t *testing.T) {
	r := renumberRunner(t, testutil.Reply{Stdout: "R096\x00" + adrOld + "\x00" + adrNew + "\x00"})
	r.Expect(headLookup, testutil.Reply{})
	got, err := reserveService(t, r, fakeReservations{held: map[string][]int{adrSeries: {29}}}).Run(
		context.Background(), "r1", testToken)
	if err != nil || got.Outcome != faninmcp.OutcomeFail || !strings.Contains(got.Log, adrNew) {
		t.Fatalf("Run = %+v, %v, want fail naming %s", got, err, adrNew)
	}
}

// see SCENARIOS CH-105
func TestVerifyScopeRenumberedCH105(t *testing.T) {
	ctx := context.Background()
	held := fakeReservations{held: map[string][]int{adrSeries: {28}}}
	t.Run("CH-105_unreadable_reservations_fail_closed", func(t *testing.T) {
		r := renumberRunner(t, testutil.Reply{Stdout: "R096\x00" + adrOld + "\x00" + adrNew + "\x00"})
		r.Expect(headLookup, testutil.Reply{})
		if got, err := reserveService(t, r, fakeReservations{err: errClosed}).Run(ctx, "r1", testToken); !errors.Is(err,
			errClosed) {
			t.Fatalf("Run = %+v, %v, want %v", got, err, errClosed)
		}
	})
	t.Run("CH-105_unreadable_renames_fail_closed", func(t *testing.T) {
		r := renumberRunner(t, testutil.Reply{Stderr: "fatal: bad revision", ExitCode: 128})
		if got, err := reserveService(t, r, held).Run(ctx, "r1", testToken); err == nil {
			t.Fatalf("Run = %+v, want an error", got)
		}
	})
	t.Run("CH-105_an_unreadable_head_tree_fails_closed", func(t *testing.T) {
		r := renumberRunner(t, addedAndDeleted)
		r.Expect(headLookup, testutil.Reply{Stderr: "fatal: bad revision", ExitCode: 128})
		if got, err := reserveService(t, r, held).Run(ctx, "r1", testToken); err == nil {
			t.Fatalf("Run = %+v, want an error", got)
		}
	})
	t.Run("CH-105_invalid_series_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: adrNew + "\x00"})
		r.Expect(scopePatch(adrNew), testutil.Reply{Stdout: addedADR})
		if got, err := reserveService(t, r, held, "no-group").Run(ctx, "r1", testToken); err == nil {
			t.Fatalf("Run = %+v, want an error", got)
		}
	})
}
