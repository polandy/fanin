package sched

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify"
)

const setupCmd = "npm ci"

var errInstall = errors.New("npm ERR! code ENOTFOUND")

// fakeInstaller records each setup as "<project> <worktree> <command>"; err fails it.
type fakeInstaller struct {
	mu  sync.Mutex
	got []string
	err error
}

func (f *fakeInstaller) Install(_ context.Context, p config.Project, worktree string) error {
	offLoop("Installer.Install")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, p.Name+" "+worktree+" "+p.VerifyRun.Maintain.Setup)
	return f.err
}

func (f *fakeInstaller) installed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.got...)
}

func maintainTask(id model.TaskID) model.Task {
	t := ownerTask(id)
	t.Labels = []string{model.LabelVerifyMaintain}
	return t
}

// setupConfig is testConfig with a verify_run on alpha whose maintain block names setupCmd.
func setupConfig() config.Config {
	cfg := testConfig()
	cfg.Projects[0].VerifyRun = &config.VerifyRun{Skill: "verify-web", Maintain: config.VerifyMaintain{
		Setup: setupCmd, SetupTimeout: config.Duration(time.Minute)}}
	return cfg
}

// settingsEnv reads the env block of the Claude settings a run started with.
func settingsEnv(t *testing.T, spec runtime.RunSpec) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(spec.Settings)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s.Env
}

// envBrokenPause waits for a1 to pause and checks its detail names env_broken and want, with no worker started.
func (h *harness) envBrokenPause(want string) {
	h.t.Helper()
	h.until(h.taskIn("a1", model.TaskPaused))
	got := h.events("a1", model.EventTaskState)
	last := got[len(got)-1]
	if !strings.Contains(last, string(model.ReasonEnvBroken)) || !strings.Contains(last, want) {
		h.t.Errorf("task detail = %q, want env_broken naming %q", last, want)
	}
	if n := len(h.rt.starts()); n != 0 {
		h.t.Errorf("starts = %d, want none", n)
	}
}

func TestMaintainRunEnv(t *testing.T) {
	parallel(t)
	t.Run("VF-59_a_maintain_run_gets_a_fresh_EVIDENCE_DIR_in_its_session", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.skills = &fakeSkills{}
		h.start()
		h.addTask(maintainTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		got := settingsEnv(t, h.startSpec(AgentName("a1", 1)))[verify.EvidenceEnv]
		want := filepath.Join(h.files.RunDir(RunID("a1", 1)), EvidenceDirName, "1")
		if got != want {
			t.Fatalf("%s = %q, want %q", verify.EvidenceEnv, got, want)
		}
		if fi, err := os.Stat(got); err != nil || !fi.IsDir() {
			t.Errorf("evidence dir %s: %v, want an existing directory", got, err)
		}
	})

	t.Run("VF-59_an_ordinary_run_gets_no_EVIDENCE_DIR", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got, ok := settingsEnv(t, h.startSpec(AgentName("a1", 1)))[verify.EvidenceEnv]; ok {
			t.Errorf("%s = %q, want none", verify.EvidenceEnv, got)
		}
	})

	t.Run("VF-59_an_evidence_dir_that_cannot_be_created_pauses_env_broken", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.skills = &fakeSkills{}
		blocker := filepath.Join(h.files.RunDir(RunID("a1", 1)), EvidenceDirName)
		if err := os.MkdirAll(filepath.Dir(blocker), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.start()
		h.addTask(maintainTask("a1"))
		h.envBrokenPause(blocker)
		before := len(h.events("a1", model.EventTaskState))
		h.s.envBroken(t.Context(), h.cfg.Projects[0], model.Run{ID: RunID("a1", 1), TaskID: "a1"}, ErrRunEnv)
		if after := len(h.events("a1", model.EventTaskState)); after != before {
			t.Errorf("task_state events = %d after a second env_broken on the ended run, want %d", after, before)
		}
	})

	t.Run("VF-59_the_setup_runs_in_the_worktree_before_the_start", func(t *testing.T) {
		h := newHarness(t, setupConfig())
		h.skills = &fakeSkills{}
		inst := &fakeInstaller{}
		h.installer = inst
		h.start()
		h.addTask(maintainTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		spec := h.startSpec(AgentName("a1", 1))
		if diff := cmp.Diff([]string{projAlpha + " " + spec.Worktree + " " + setupCmd}, inst.installed()); diff != "" {
			t.Errorf("installed (-want +got):\n%s", diff)
		}
	})

	t.Run("VF-59_an_ordinary_run_gets_no_setup", func(t *testing.T) {
		h := newHarness(t, setupConfig())
		inst := &fakeInstaller{}
		h.installer = inst
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := inst.installed(); len(got) != 0 {
			t.Errorf("installed = %v, want none", got)
		}
	})

	t.Run("VF-59_a_failed_setup_pauses_env_broken_before_any_start", func(t *testing.T) {
		h := newHarness(t, setupConfig())
		h.skills = &fakeSkills{}
		h.installer = &fakeInstaller{err: errInstall}
		h.start()
		h.addTask(maintainTask("a1"))
		h.envBrokenPause(errInstall.Error())
	})

	t.Run("VF-59_a_setup_without_installer_pauses_env_broken", func(t *testing.T) {
		h := newHarness(t, setupConfig())
		h.skills = &fakeSkills{}
		h.start()
		h.addTask(maintainTask("a1"))
		h.envBrokenPause(ErrNoInstaller.Error())
	})
}

// setupRunner records the command it is given and answers err.
type setupRunner struct {
	got runtime.Cmd
	err error
}

func (r *setupRunner) Run(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
	r.got = c
	return runtime.Result{}, r.err
}

func TestCommandInstaller(t *testing.T) {
	p := setupConfig().Projects[0]
	t.Run("VF-59_runs_the_setup_through_sh_in_the_worktree", func(t *testing.T) {
		r := &setupRunner{}
		if err := (CommandInstaller{Runner: r}).Install(t.Context(), p, "/wt/a1"); err != nil {
			t.Fatal(err)
		}
		want := runtime.Cmd{Argv: []string{"sh", "-c", setupCmd}, Dir: "/wt/a1", Timeout: time.Minute}
		if diff := cmp.Diff(want, r.got); diff != "" {
			t.Errorf("cmd (-want +got):\n%s", diff)
		}
	})
	t.Run("VF-59_a_failed_setup_names_the_command_and_cause", func(t *testing.T) {
		err := (CommandInstaller{Runner: &setupRunner{err: errInstall}}).Install(t.Context(), p, "/wt/a1")
		if !errors.Is(err, errInstall) || !strings.Contains(err.Error(), setupCmd) {
			t.Errorf("err = %v, want it to wrap %v and name %q", err, errInstall, setupCmd)
		}
	})
}
