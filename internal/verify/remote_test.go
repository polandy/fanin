package verify

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	builderHost = "builder"
	projBeta    = "beta"
	projGamma   = "gamma"
)

func remoteService(t *testing.T, local runtime.Runner, hosts HostRunners, clk clock.Clock, runs *fakeRuns,
	ps ...config.Project) *Service {
	t.Helper()
	var wrapped HostRunners
	if hosts != nil {
		wrapped = func(h string) (runtime.Runner, error) {
			r, err := hosts(h)
			if err != nil {
				return nil, err
			}
			return noHistory{r}, nil
		}
	}
	s, err := New(Deps{Config: config.Config{Projects: ps}, Runs: runs, Runner: noHistory{local}, Hosts: wrapped, Clock: clk,
		Leases: NewLeases(), OnHost: onHost, Tree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
			return testTree, true, nil
		}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

// onHost is sched.OnTaskHost, which this package cannot import.
func onHost(p config.Project, task model.Task) config.Project {
	if task.Host != "" {
		p.Host = task.Host
	}
	return p
}

func only(r runtime.Runner) HostRunners {
	return func(h string) (runtime.Runner, error) {
		if h != builderHost {
			return nil, fmt.Errorf("unknown host %s", h)
		}
		return r, nil
	}
}

// TestRemoteVerifyRH18 covers RH-18: every step and the scope diff run on the project's host, never locally.
func TestRemoteVerifyRH18(t *testing.T) {
	ctx := context.Background()
	t.Run("RH-18_steps_run_as_sh_c_in_the_remote_worktree_with_the_timeout", func(t *testing.T) {
		local, host := testutil.NewRecordingRunner(t), testutil.NewRecordingRunner(t)
		host.Expect(sh("make lint"), testutil.Reply{})
		runs := runsOf(map[model.RunID]string{"r1": projAlpha})
		s := remoteService(t, local, only(host), clock.NewManual(time.Time{}), runs,
			project(projAlpha, builderHost, lint))
		got, err := s.Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
		c := host.Calls()[0]
		if c.Dir != testTree || c.Timeout != testTimeout || !strings.Contains(strings.Join(c.Env, " "), "FANIN_PROJECT=alpha") {
			t.Errorf("call in %q timeout %s env %v, want %s, %s and the project", c.Dir, c.Timeout, c.Env, testTree,
				testTimeout)
		}
		local.Done()
		host.Done()
	})
	t.Run("RH-18_scope_diff_and_head_read_run_on_the_host", func(t *testing.T) {
		local, host := testutil.NewRecordingRunner(t), testutil.NewRecordingRunner(t)
		host.Expect(scopeDiff,
			testutil.Reply{Stdout: "docs/a.md\x00"})
		host.Expect(sh("make lint"), testutil.Reply{})
		runs := runsOf(map[model.RunID]string{"r1": projAlpha})
		runs.runs["r1"] = model.Task{ID: "alpha-7", Project: projAlpha, AllowedPaths: []string{"docs/**"}}
		p := project(projAlpha, builderHost, lint)
		p.Base = "main"
		s := remoteService(t, local, only(host), clock.NewManual(time.Time{}), runs, p)
		if got, err := s.Run(ctx, "r1", testToken); err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
		local.Done()
		host.Done()
	})
	t.Run("RH-18_a_host_without_a_runner_is_an_error_and_nothing_runs", func(t *testing.T) {
		local := testutil.NewRecordingRunner(t)
		runs := runsOf(map[model.RunID]string{"r1": projAlpha})
		s := remoteService(t, local, nil, clock.NewManual(time.Time{}), runs, project(projAlpha, builderHost, lint))
		if _, err := s.Run(ctx, "r1", testToken); !errors.Is(err, ErrNoHostRunner) {
			t.Errorf("err = %v, want ErrNoHostRunner", err)
		}
		local.Done()
	})
}

// TestVerifyRunsOnTheTasksHost covers SCENARIOS LD-14: the task's host decides, not the project's.
func TestVerifyRunsOnTheTasksHost(t *testing.T) {
	for _, tc := range []struct {
		name, project, task string
		remote              bool
	}{
		{"LD-14_a_remote_task_of_a_local_project", config.HostLocal, builderHost, true},
		{"LD-14_a_task_kept_on_another_host", otherHost, builderHost, true},
		{"LD-14_a_local_task_of_a_remote_project", builderHost, config.HostLocal, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local, host := testutil.NewRecordingRunner(t), testutil.NewRecordingRunner(t)
			want := local
			if tc.remote {
				want = host
			}
			want.Expect(sh("make lint"), testutil.Reply{})
			runs := runsOf(map[model.RunID]string{"r1": projAlpha})
			runs.runs["r1"] = model.Task{ID: "alpha-7", Project: projAlpha, Host: tc.task}
			s := remoteService(t, local, only(host), clock.NewManual(time.Time{}), runs, project(projAlpha, tc.project, lint))
			if got, err := s.Run(context.Background(), "r1", testToken); err != nil || got.Outcome != faninmcp.OutcomePass {
				t.Fatalf("Run = %+v, %v, want pass", got, err)
			}
			local.Done()
			host.Done()
		})
	}
}

// TestRemoteVerifyLeaseRH19 covers RH-19: the heavy lease is per host, remote hosts included.
func TestRemoteVerifyLeaseRH19(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*Service, *gateRunner, *signalClock) {
		t.Helper()
		g := &gateRunner{started: make(chan string, 4), release: make(chan runtime.Result)}
		clk := &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 4)}
		runs := runsOf(map[model.RunID]string{"r1": projAlpha, "r2": projBeta, "r3": projGamma})
		s := remoteService(t, testutil.NewRecordingRunner(t), func(string) (runtime.Runner, error) { return g, nil },
			clk, runs, project(projAlpha, builderHost, unit), project(projBeta, builderHost, unit),
			project(projGamma, otherHost, unit))
		return s, g, clk
	}
	start := func(s *Service, id model.RunID) <-chan error {
		done := make(chan error, 1)
		go func() { _, err := s.Run(ctx, id, testToken); done <- err }()
		return done
	}
	t.Run("RH-19_two_heavy_steps_on_one_remote_host_do_not_overlap", func(t *testing.T) {
		s, g, clk := setup(t)
		first := start(s, "r1")
		<-g.started
		second := start(s, "r2")
		<-clk.armed
		select {
		case <-g.started:
			t.Fatal("second heavy step started while the host's lease is held")
		default:
		}
		g.release <- runtime.Result{}
		if err := <-first; err != nil {
			t.Fatalf("first: %v", err)
		}
		<-g.started
		g.release <- runtime.Result{}
		if err := <-second; err != nil {
			t.Errorf("second: %v", err)
		}
	})
	t.Run("RH-19_a_heavy_step_on_another_host_does_not_wait", func(t *testing.T) {
		s, g, _ := setup(t)
		first := start(s, "r1")
		<-g.started
		other := start(s, "r3")
		<-g.started
		g.release <- runtime.Result{}
		g.release <- runtime.Result{}
		for _, ch := range []<-chan error{first, other} {
			if err := <-ch; err != nil {
				t.Errorf("run: %v", err)
			}
		}
	})
}

// TestRemoteVerifyFailuresRH20 covers RH-20: a step that ssh could not run is an error, a timeout is the step's.
func TestRemoteVerifyFailuresRH20(t *testing.T) {
	ctx := context.Background()
	run := func(t *testing.T, reply testutil.Reply) (faninmcp.VerifyResult, error) {
		t.Helper()
		host := testutil.NewRecordingRunner(t)
		host.Expect(sh("make lint"), reply)
		runs := runsOf(map[model.RunID]string{"r1": projAlpha})
		s := remoteService(t, testutil.NewRecordingRunner(t), only(host), clock.NewManual(time.Time{}), runs,
			project(projAlpha, builderHost, lint))
		return s.Run(ctx, "r1", testToken)
	}
	t.Run("RH-20_unreachable_host_is_an_error_never_a_pass", func(t *testing.T) {
		unreach := fmt.Errorf("%w: host builder: ssh could not connect", sshexec.ErrHostUnreachable)
		got, err := run(t, testutil.Reply{Err: unreach})
		if !errors.Is(err, sshexec.ErrHostUnreachable) || got.Outcome == faninmcp.OutcomePass {
			t.Errorf("Run = %+v, %v, want ErrHostUnreachable and no pass", got, err)
		}
	})
	t.Run("RH-20_a_missing_sh_is_an_error", func(t *testing.T) {
		_, err := run(t, testutil.Reply{Err: fmt.Errorf("sh on host builder: %w", runtime.ErrProgramMissing)})
		if !errors.Is(err, runtime.ErrProgramMissing) {
			t.Errorf("err = %v, want ErrProgramMissing", err)
		}
	})
	t.Run("RH-20_a_step_past_verify_timeout_is_a_timeout", func(t *testing.T) {
		got, err := run(t, testutil.Reply{Err: runtime.ErrTimeout})
		if err != nil || got.Outcome != faninmcp.OutcomeTimeout || got.Step != stepLint {
			t.Errorf("Run = %+v, %v, want timeout of lint", got, err)
		}
	})
	t.Run("RH-20_a_failing_remote_step_is_a_fail", func(t *testing.T) {
		got, err := run(t, testutil.Reply{ExitCode: 2})
		if err != nil || got.Outcome != faninmcp.OutcomeFail {
			t.Errorf("Run = %+v, %v, want fail", got, err)
		}
	})
}

// TestRemoteReadRH18 covers RH-18: the scope check's file reads and listings run on the host; only a missing path
// is fs.ErrNotExist, every other failure stays an error.
func TestRemoteReadRH18(t *testing.T) {
	ctx := context.Background()
	p := project(projAlpha, builderHost, lint)
	unreach := fmt.Errorf("%w: host builder", sshexec.ErrHostUnreachable)
	cases := []struct {
		name    string
		reply   testutil.Reply
		list    bool
		want    string
		wantErr error
	}{
		{name: "RH-18_file_present", reply: testutil.Reply{Stdout: "body"}, want: "body"},
		{name: "RH-18_file_missing", reply: testutil.Reply{ExitCode: missingExit}, wantErr: fs.ErrNotExist},
		{name: "RH-18_file_unreadable_is_an_error", reply: testutil.Reply{ExitCode: 1, Stderr: "Permission denied"}},
		{name: "RH-18_file_host_unreachable", reply: testutil.Reply{Err: unreach}, wantErr: sshexec.ErrHostUnreachable},
		{name: "RH-18_dir_listed", reply: testutil.Reply{Stdout: "a.md\nb.md\n"}, list: true, want: "a.md,b.md"},
		{name: "RH-18_dir_missing", reply: testutil.Reply{ExitCode: missingExit}, list: true, wantErr: fs.ErrNotExist},
		{name: "RH-18_dir_unreadable_is_an_error", reply: testutil.Reply{ExitCode: 2}, list: true},
		{name: "RH-18_dir_host_unreachable", reply: testutil.Reply{Err: unreach}, list: true,
			wantErr: sshexec.ErrHostUnreachable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := testutil.NewRecordingRunner(t)
			s := &Service{}
			var got string
			var err error
			if tc.list {
				host.Expect([]string{"sh", "-c", listScript, "sh", "docs"}, tc.reply)
				var names []string
				names, err = s.listDir(ctx, host, p, testTree)("docs")
				got = strings.Join(names, ",")
			} else {
				host.Expect([]string{"sh", "-c", readScript, "sh", "docs/a.md"}, tc.reply)
				var b []byte
				b, err = s.readFile(ctx, host, p, testTree)("docs/a.md")
				got = string(b)
			}
			wantFail := tc.wantErr != nil || strings.Contains(tc.name, "error")
			if (err != nil) != wantFail || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("err = %v, want %v (fail %v)", err, tc.wantErr, wantFail)
			}
			if tc.wantErr == nil && !wantFail && got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if wantFail && tc.wantErr == nil && errors.Is(err, fs.ErrNotExist) {
				t.Errorf("err = %v, an unreadable path must not read as missing", err)
			}
			if c := host.Calls()[0]; c.Dir != testTree {
				t.Errorf("ran in %q, want %s", c.Dir, testTree)
			}
			host.Done()
		})
	}
}
