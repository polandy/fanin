package hook

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	project  = "alpha"
	task     = model.TaskID("alpha-1")
	pr       = 42
	command  = "/srv/alpha/deploy.sh --prod"
	mergeSHA = "0123456789abcdef"
	runID    = "alpha-1-0123456"
	stateDir = "/var/lib/fanin"
	lastLine = "deploy: host unreachable"
)

var (
	epoch      = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	errNoShell = errors.New("exec: sh: not found")
)

// fakeRunner records each call and answers with res and err; during, when set, runs inside the call.
type fakeRunner struct {
	mu     sync.Mutex
	calls  []runtime.Cmd
	res    runtime.Result
	err    error
	during func(ctx context.Context) error
}

func (f *fakeRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, cmd)
	during := f.during
	f.mu.Unlock()
	if during != nil {
		if err := during(ctx); err != nil {
			return runtime.Result{}, err
		}
	}
	return f.res, f.err
}

func (f *fakeRunner) cmds() []runtime.Cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runtime.Cmd(nil), f.calls...)
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(epoch))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	return st
}

func request() Request {
	return Request{Project: project, Task: task, PR: pr, Command: command, Dir: stateDir, MergeSHA: mergeSHA}
}

func holds(t *testing.T, st *store.Store) []model.Hold {
	t.Helper()
	hs, err := st.Holds(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

// events returns the type of every logged event; hold events carry no task.
func events(t *testing.T, st *store.Store) []model.EventType {
	t.Helper()
	evs, err := st.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.EventType
	for _, ev := range evs {
		out = append(out, ev.Type)
	}
	return out
}

func exitErr(stderr string) error {
	return &runtime.ExitError{Argv: []string{Shell, ShellFlag, command}, Code: 1, StderrTail: stderr}
}

func TestRun(t *testing.T) {
	t.Run("MG-1_runs_once_in_the_state_dir_with_the_env_under_a_hold_it_lifts", func(t *testing.T) {
		st := newStore(t)
		r := &fakeRunner{}
		var during []model.Hold
		r.during = func(context.Context) error {
			during = holds(t, st)
			return nil
		}
		if err := newHook(st, r, nil).Run(context.Background(), request()); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		want := []runtime.Cmd{{Argv: []string{Shell, ShellFlag, command}, Dir: stateDir, Timeout: DefaultTimeout,
			Env: []string{EnvProject + "=" + project, EnvPR + "=42", EnvMergeSHA + "=" + mergeSHA,
				EnvHookRunID + "=" + runID, EnvTaskID + "=" + string(task), EnvHookAttempt + "=1"}}}
		if diff := cmp.Diff(want, r.cmds()); diff != "" {
			t.Errorf("runner calls (-want +got):\n%s", diff)
		}
		for _, c := range r.cmds() {
			for _, e := range c.Env {
				if strings.Contains(e, "LANE") {
					t.Errorf("env %q carries a lane", e)
				}
			}
		}
		if len(during) != 1 || during[0].Kind != model.HoldMerge || during[0].Reason != RunningReason(pr) {
			t.Errorf("holds during the hook = %+v, want one merge hold %q", during, RunningReason(pr))
		}
		if hs := holds(t, st); len(hs) != 0 {
			t.Errorf("holds after the hook = %+v, want none", hs)
		}
		wantEv := []model.EventType{model.EventHoldSet, model.EventHookStarted, model.EventHoldLifted,
			model.EventHookFinished}
		if diff := cmp.Diff(wantEv, events(t, st)); diff != "" {
			t.Errorf("events (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-1_no_command_runs_nothing_and_holds_nothing", func(t *testing.T) {
		st := newStore(t)
		r := &fakeRunner{}
		req := request()
		req.Command = ""
		if err := newHook(st, r, nil).Run(context.Background(), req); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if c := r.cmds(); len(c) != 0 {
			t.Errorf("runner calls = %v, want none", c)
		}
		if hs := holds(t, st); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})

	fails := []struct {
		name string
		res  runtime.Result
		err  error
		last string
	}{
		{"MG-4_failed_hook_holds_with_the_last_stderr_line",
			runtime.Result{Stdout: []byte("step 1\n")}, exitErr("step 2\n" + lastLine + "\n\n"), lastLine},
		{"MG-4_failed_hook_without_stderr_names_the_last_stdout_line",
			runtime.Result{Stdout: []byte("step 1\n" + lastLine + "\n")}, exitErr(""), lastLine},
		{"MG-4_hook_that_cannot_start_names_the_cause",
			runtime.Result{}, errNoShell, errNoShell.Error()},
	}
	for _, tc := range fails {
		t.Run(tc.name, func(t *testing.T) {
			st := newStore(t)
			r := &fakeRunner{res: tc.res, err: tc.err}
			err := newHook(st, r, nil).Run(context.Background(), request())
			var failed *FailedError
			if !errors.Is(err, ErrFailed) || !errors.As(err, &failed) {
				t.Fatalf("Run = %v, want a *FailedError matching ErrFailed", err)
			}
			hs := holds(t, st)
			if len(hs) != 1 || hs[0].Kind != model.HoldMerge || hs[0].Reason != FailedPrefix+tc.last {
				t.Fatalf("holds = %+v, want one merge hold %q", hs, FailedPrefix+tc.last)
			}
			if failed.LastLine != tc.last || failed.HoldID != hs[0].ID || failed.PR != pr ||
				failed.Project != project {
				t.Errorf("FailedError = %+v, want last line %q and hold %s", failed, tc.last, hs[0].ID)
			}
			for _, part := range []string{project, "#42", tc.last, "fanin hold lift " + hs[0].ID} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not name %q", err, part)
				}
			}
			wantEv := []model.EventType{model.EventHoldSet, model.EventHookStarted, model.EventHookFailed}
			if diff := cmp.Diff(wantEv, events(t, st)); diff != "" {
				t.Errorf("events (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("MG-5_holder_stopped_inside_the_hook_keeps_the_hold", func(t *testing.T) {
		st := newStore(t)
		ctx, cancel := context.WithCancel(context.Background())
		r := &fakeRunner{during: func(ctx context.Context) error {
			cancel()
			<-ctx.Done()
			return ctx.Err()
		}}
		err := newHook(st, r, nil).Run(ctx, request())
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrFailed) {
			t.Fatalf("Run = %v, want context.Canceled, not ErrFailed", err)
		}
		hs := holds(t, st)
		if len(hs) != 1 || hs[0].Reason != RunningReason(pr) {
			t.Errorf("holds = %+v, want the running hold kept", hs)
		}
		wantEv := []model.EventType{model.EventHoldSet, model.EventHookStarted}
		if diff := cmp.Diff(wantEv, events(t, st)); diff != "" {
			t.Errorf("events (-want +got):\n%s", diff)
		}
	})

	invalid := []struct {
		name string
		edit func(*Request)
	}{
		{"no_project", func(r *Request) { r.Project = "" }},
		{"no_pr", func(r *Request) { r.PR = 0 }},
		{"no_dir", func(r *Request) { r.Dir = "" }},
	}
	for _, tc := range invalid {
		t.Run("MG-1_refuses_a_request_with_"+tc.name, func(t *testing.T) {
			st := newStore(t)
			r := &fakeRunner{}
			req := request()
			tc.edit(&req)
			if err := newHook(st, r, nil).Run(context.Background(), req); !errors.Is(err, ErrInvalid) {
				t.Errorf("Run = %v, want ErrInvalid", err)
			}
			if c := r.cmds(); len(c) != 0 {
				t.Errorf("runner calls = %v, want none", c)
			}
		})
	}

	t.Run("MG-5_an_unwritable_hold_runs_no_hook", func(t *testing.T) {
		st := newStore(t)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		r := &fakeRunner{}
		if err := newHook(st, r, nil).Run(context.Background(), request()); err == nil || errors.Is(err, ErrFailed) {
			t.Errorf("Run = %v, want a store error", err)
		}
		if c := r.cmds(); len(c) != 0 {
			t.Errorf("runner calls = %v, want none: no hook without its hold", c)
		}
	})

	for _, tc := range []struct {
		name string
		err  error
	}{{"lift", nil}, {"failure", exitErr(lastLine)}} {
		t.Run("MG-4_an_unwritable_"+tc.name+"_after_the_hook_is_an_error", func(t *testing.T) {
			st := newStore(t)
			r := &fakeRunner{err: tc.err, during: func(context.Context) error { return st.Close() }}
			err := newHook(st, r, nil).Run(context.Background(), request())
			if err == nil || errors.Is(err, ErrFailed) {
				t.Errorf("Run = %v, want a store error, not a verdict", err)
			}
		})
	}
}

// newHook is a Hook on st and r with clk, or a manual clock when clk is nil.
func newHook(st *store.Store, r runtime.Runner, clk clock.Clock) *Hook {
	if clk == nil {
		clk = clock.NewManual(epoch)
	}
	return New(st, runtime.Timed(r, clk, slog.New(slog.DiscardHandler)), clk, slog.New(slog.DiscardHandler))
}

// see SCENARIOS MG-21
func TestRunIdentity(t *testing.T) {
	t.Run("MG-21_the_retry_keeps_the_run_id_reuses_the_running_hold_and_counts_the_attempt", func(t *testing.T) {
		st := newStore(t)
		r := &fakeRunner{}
		ctx, cancel := context.WithCancel(context.Background())
		r.during = func(ctx context.Context) error {
			cancel()
			<-ctx.Done()
			return ctx.Err()
		}
		if err := newHook(st, r, nil).Run(ctx, request()); !errors.Is(err, context.Canceled) {
			t.Fatalf("first Run = %v, want context.Canceled", err)
		}
		hs := holds(t, st)
		if len(hs) != 1 {
			t.Fatalf("holds after the cut = %+v, want the running hold", hs)
		}
		r.during = nil
		req := request()
		req.Attempt, req.HoldID = 2, hs[0].ID
		if err := newHook(st, r, nil).Run(context.Background(), req); err != nil {
			t.Fatalf("second Run = %v, want nil", err)
		}
		var ids, attempts []string
		for _, c := range r.cmds() {
			for _, e := range c.Env {
				if v, ok := strings.CutPrefix(e, EnvHookRunID+"="); ok {
					ids = append(ids, v)
				}
				if v, ok := strings.CutPrefix(e, EnvHookAttempt+"="); ok {
					attempts = append(attempts, v)
				}
			}
		}
		if diff := cmp.Diff([]string{runID, runID}, ids); diff != "" {
			t.Errorf("run ids (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"1", "2"}, attempts); diff != "" {
			t.Errorf("attempts (-want +got):\n%s", diff)
		}
		if hs := holds(t, st); len(hs) != 0 {
			t.Errorf("holds after the retry = %+v, want the running hold lifted", hs)
		}
		wantEv := []model.EventType{model.EventHoldSet, model.EventHookStarted, model.EventHookStarted,
			model.EventHoldLifted, model.EventHookFinished}
		if diff := cmp.Diff(wantEv, events(t, st)); diff != "" {
			t.Errorf("events (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-21_the_run_id_is_the_task_and_the_short_merge_sha", func(t *testing.T) {
		cases := []struct{ sha, want string }{
			{mergeSHA, runID},
			{"abc", "alpha-1-abc"},
		}
		for _, c := range cases {
			if got := RunID(task, c.sha); got != c.want {
				t.Errorf("RunID(%q, %q) = %q, want %q", task, c.sha, got, c.want)
			}
		}
	})

	t.Run("MG-21_an_attempt_out_of_range_is_invalid", func(t *testing.T) {
		req := request()
		req.Attempt = 3
		if err := newHook(newStore(t), &fakeRunner{}, nil).Run(context.Background(), req); !errors.Is(err, ErrInvalid) {
			t.Errorf("Run = %v, want ErrInvalid", err)
		}
	})
}

// see SCENARIOS RP-24, RP-25
func TestRunResultFile(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want Outcome
	}{
		{"RP-24_a_hook_that_ends_writes_exit_0", nil, Outcome{ExitCode: 0, FinishedAt: epoch}},
		{"RP-24_a_failed_hook_writes_its_exit_code_and_last_line", exitErr("step\n" + lastLine + "\n"),
			Outcome{ExitCode: 1, FinishedAt: epoch, LastLine: lastLine}},
		{"RP-24_a_hook_that_cannot_start_writes_an_unknown_exit", errNoShell,
			Outcome{ExitCode: ExitUnknown, FinishedAt: epoch, LastLine: errNoShell.Error()}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := request()
			req.Result = filepath.Join(t.TempDir(), ResultName(pr))
			err := newHook(newStore(t), &fakeRunner{err: c.err}, nil).Run(context.Background(), req)
			if (c.err == nil) != (err == nil) || (err != nil && !errors.Is(err, ErrFailed)) {
				t.Fatalf("Run = %v, want nil or ErrFailed as the hook ended", err)
			}
			got, err := ReadOutcome(req.Result)
			if err != nil {
				t.Fatalf("ReadOutcome: %v", err)
			}
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("outcome (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("RP-25_a_hook_cut_off_writes_no_result_file", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		r := &fakeRunner{during: func(ctx context.Context) error {
			cancel()
			<-ctx.Done()
			return ctx.Err()
		}}
		req := request()
		req.Result = filepath.Join(t.TempDir(), ResultName(pr))
		if err := newHook(newStore(t), r, nil).Run(ctx, req); !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want context.Canceled", err)
		}
		if _, err := ReadOutcome(req.Result); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("ReadOutcome = %v, want os.ErrNotExist", err)
		}
	})
	t.Run("RP-25_a_malformed_result_file_is_an_error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ResultName(pr))
		if err := os.WriteFile(path, []byte(`{"exit_code":`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadOutcome(path); !errors.Is(err, ErrMalformedResult) {
			t.Errorf("ReadOutcome = %v, want ErrMalformedResult", err)
		}
	})
}

func TestRunStopAll(t *testing.T) {
	t.Run("MG-9_stop_all_holds_with_a_stop_hold_while_running_and_after_a_failure", func(t *testing.T) {
		st := newStore(t)
		var during []model.Hold
		r := &fakeRunner{err: exitErr(lastLine + "\n"), during: func(context.Context) error {
			during = holds(t, st)
			return nil
		}}
		req := request()
		req.Hold = model.HoldStop
		err := newHook(st, r, nil).Run(context.Background(), req)
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("Run = %v, want ErrFailed", err)
		}
		if len(during) != 1 || during[0].Kind != model.HoldStop {
			t.Errorf("holds during the hook = %+v, want one stop hold", during)
		}
		hs := holds(t, st)
		if len(hs) != 1 || hs[0].Kind != model.HoldStop || hs[0].Reason != FailedPrefix+lastLine {
			t.Fatalf("holds = %+v, want one stop hold %q", hs, FailedPrefix+lastLine)
		}
	})

	t.Run("MG-9_stop_all_lifts_its_hold_on_success", func(t *testing.T) {
		st := newStore(t)
		req := request()
		req.Hold = model.HoldStop
		if err := newHook(st, &fakeRunner{}, nil).Run(context.Background(), req); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if hs := holds(t, st); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})

	t.Run("MG-9_refuses_an_unknown_hold_kind", func(t *testing.T) {
		st := newStore(t)
		r := &fakeRunner{}
		req := request()
		req.Hold = model.HoldCI
		if err := newHook(st, r, nil).Run(context.Background(), req); !errors.Is(err, ErrInvalid) {
			t.Errorf("Run = %v, want ErrInvalid", err)
		}
		if c := r.cmds(); len(c) != 0 {
			t.Errorf("runner calls = %v, want none", c)
		}
	})
}

func TestRunTimeout(t *testing.T) {
	const timeout = 10 * time.Minute
	for _, kind := range []model.HoldKind{model.HoldMerge, model.HoldStop} {
		t.Run("MG-10_a_hook_past_its_timeout_is_killed_and_fails_with_a_"+string(kind)+"_hold", func(t *testing.T) {
			st := newStore(t)
			clk := clock.NewManual(epoch)
			r := &fakeRunner{during: func(ctx context.Context) error {
				clk.Advance(timeout)
				<-ctx.Done()
				return ctx.Err()
			}}
			req := request()
			req.Hold, req.Timeout = kind, timeout
			err := newHook(st, r, clk).Run(context.Background(), req)
			var failed *FailedError
			if !errors.As(err, &failed) || !errors.Is(err, ErrFailed) {
				t.Fatalf("Run = %v, want a *FailedError", err)
			}
			if failed.LastLine != TimeoutLine(timeout) {
				t.Errorf("last line = %q, want %q", failed.LastLine, TimeoutLine(timeout))
			}
			hs := holds(t, st)
			if len(hs) != 1 || hs[0].Kind != kind || hs[0].Reason != FailedPrefix+TimeoutLine(timeout) {
				t.Fatalf("holds = %+v, want one %s hold naming the timeout", hs, kind)
			}
		})
	}

	t.Run("MG-10_a_hook_within_its_timeout_lifts_its_hold", func(t *testing.T) {
		st := newStore(t)
		clk := clock.NewManual(epoch)
		req := request()
		req.Timeout = timeout
		if err := newHook(st, &fakeRunner{}, clk).Run(context.Background(), req); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if hs := holds(t, st); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})
}
