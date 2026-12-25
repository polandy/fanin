package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/runtmp"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
)

const tempRun = "t1-run-1"

// see SCENARIOS SP-39
func TestRunTemp(t *testing.T) {
	remote := config.Config{Hosts: map[string]config.Host{hostNUC: {Name: hostNUC, Address: "nuc.example"}}}

	t.Run("SP-39_a_daemon_without_a_base_keeps_no_directories", func(t *testing.T) {
		temp := runTempOf(remote, deps{})
		if temp != nil || verifyTemp(temp) != nil {
			t.Error("a run temp without a base, want none: tests must not sweep the host's root")
		}
		if dir, err := agentTemp(t.Context(), temp, tempRun); err != nil || dir != "" {
			t.Errorf("agentTemp = %q, %v; want none", dir, err)
		}
	})

	t.Run("SP-39_reviews_get_the_run_directory_and_verify_steps_a_sub-directory", func(t *testing.T) {
		base := t.TempDir()
		temp := runTempOf(remote, deps{tempBase: base, runner: testutil.NewRecordingRunner(t)})
		want := filepath.Join(runtmp.Dirs{Base: base, UID: os.Getuid()}.Root(), tempRun)
		if dir, err := agentTemp(t.Context(), temp, tempRun); err != nil || dir != want {
			t.Errorf("agentTemp = %q, %v; want %q", dir, err, want)
		}
		if dir, err := verifyTemp(temp)(t.Context(), config.HostLocal, tempRun); err != nil || dir != filepath.Join(want, runtmp.VerifySub) {
			t.Errorf("verifyTemp = %q, %v; want %s below %q", dir, err, runtmp.VerifySub, want)
		}
	})

	t.Run("SP-39_a_remote_host_is_reached_over_ssh_and_an_unknown_one_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		temp := runTempOf(remote, deps{tempBase: t.TempDir(), runner: failingSSH{r}})
		if _, err := temp.Make(t.Context(), hostNUC, tempRun, ""); !errors.Is(err, errSSHSeen) {
			t.Errorf("Make on nuc = %v, want the ssh call", err)
		}
		if _, err := temp.Make(t.Context(), "other", tempRun, ""); !errors.Is(err, runtmp.ErrNoHost) {
			t.Errorf("Make on an unknown host = %v, want ErrNoHost", err)
		}
	})

	t.Run("SP-39_a_directory_that_cannot_be_made_stops_the_review", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, origin)
		base := filepath.Join(t.TempDir(), "missing")
		rv.temp = runTempOf(cfg, deps{tempBase: base, runner: r})
		run := reviewRun
		run.ID = tempRun
		if _, err := rv.Review(t.Context(), betaOf(t, cfg), run, ghPRNumber, reviewHead, ""); err == nil || !strings.Contains(err.Error(), base) {
			t.Errorf("Review = %v, want an error naming %s", err, base)
		}
	})

	t.Run("SP-39_schedDeps_hands_it_to_the_workers_the_reviews_and_the_verify_runs", func(t *testing.T) {
		cfg, err := config.Load(faninConfig(t))
		if err != nil {
			t.Fatal(err)
		}
		d := deps{getenv: func(string) string { return "" }, clock: clock.NewManual(t0), tempBase: t.TempDir(),
			runner: testutil.NewRecordingRunner(t),
			workers: func(config.Config, *slog.Logger) (runtime.WorkerRuntime, sched.Picker) {
				return idleWorkers{}, idleWorkers{}
			}}
		sd, err := schedDeps(cfg, nil, nil, slog.New(slog.DiscardHandler), d)
		if err != nil {
			t.Fatal(err)
		}
		rv, _ := sd.Reviewer.(*reviews)
		vr, _ := sd.Verifier.(*verifyRuns)
		if sd.Temp == nil || rv == nil || rv.temp == nil || vr == nil || vr.temp == nil {
			t.Errorf("Temp = %v, reviewer %+v, verifier %+v; want all wired", sd.Temp, rv, vr)
		}
	})
}

// TestSchedDepsWireTheSpread covers SCENARIOS LD-13 and LD-17: the scheduler gets the cores and the mirror check.
func TestSchedDepsWireTheSpread(t *testing.T) {
	cfg, err := config.Load(faninConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	d := deps{getenv: func(string) string { return "" }, clock: clock.NewManual(t0), tempBase: t.TempDir(),
		runner: testutil.NewRecordingRunner(t),
		workers: func(config.Config, *slog.Logger) (runtime.WorkerRuntime, sched.Picker) {
			return idleWorkers{}, idleWorkers{}
		}}
	sd, err := schedDeps(cfg, nil, nil, slog.New(slog.DiscardHandler), d)
	if err != nil {
		t.Fatal(err)
	}
	if sd.HostCores == nil || sd.HostMirror == nil {
		t.Fatalf("HostCores set: %v, HostMirror set: %v; want both wired", sd.HostCores != nil, sd.HostMirror != nil)
	}
	if n, ok := sd.HostCores(config.HostLocal); !ok || n < 1 {
		t.Errorf("HostCores(%s) = %d, %v; want this host's cores", config.HostLocal, n, ok)
	}
	if err := sd.HostMirror(config.Project{Name: project}, hostBox); !errors.Is(err, mirror.ErrNoMirror) {
		t.Errorf("HostMirror of a host without a mirror = %v, want %v", err, mirror.ErrNoMirror)
	}
}

var errSSHSeen = errors.New("ssh seen")

// failingSSH answers every ssh call with errSSHSeen.
type failingSSH struct{ runtime.Runner }

func (f failingSSH) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if cmd.Argv[0] == sshexec.Program {
		return runtime.Result{}, errSSHSeen
	}
	return f.Runner.Run(ctx, cmd)
}
