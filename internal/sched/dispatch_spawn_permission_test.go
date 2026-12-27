package sched

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/quota"
)

const (
	kindEndpoint  = "local"
	modelEndpoint = "coder"
)

// endpointKind is a worker kind that talks to a local endpoint.
func endpointKind() config.WorkerKind {
	return config.WorkerKind{Runtime: config.RuntimeHerdr, Models: []string{modelEndpoint},
		DefaultModel: modelEndpoint, Endpoint: &config.Endpoint{BaseURL: "http://127.0.0.1:8080",
			Models: map[string]string{modelEndpoint: "vendor/coder-1"}, ConfigDir: "/srv/fanin/claude-local"}}
}

// endpointConfig is testConfig whose project alpha runs an endpoint kind.
func endpointConfig() config.Config {
	cfg := testConfig()
	cfg.WorkerKinds[kindEndpoint] = endpointKind()
	cfg.Projects[0].WorkerKind = kindEndpoint
	return cfg
}

// runMode is the permission mode the run_started event of id records.
func (h *harness) runMode(id model.RunID) model.PermissionMode {
	h.t.Helper()
	mode, err := h.st.RunPermissionMode(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return mode
}

// assertStartedIn checks the last start's argv mode and the mode run id's run_started event records.
func (h *harness) assertStartedIn(id model.RunID, want model.PermissionMode) {
	h.t.Helper()
	starts := h.rt.starts()
	if len(starts) == 0 {
		h.t.Fatal("no start")
	}
	if got := starts[len(starts)-1].PermissionMode; got != want {
		h.t.Errorf("spec permission mode = %q; want %q", got, want)
	}
	if got := h.runMode(id); got != want {
		h.t.Errorf("run_started permission mode of %s = %q; want %q", id, got, want)
	}
}

// TestRunPermissionModePM18 covers SCENARIOS PM-18: a run starts in its kind's permission mode and its run_started
// event records it; a kind without an endpoint runs auto, as before (MC-13).
func TestRunPermissionModePM18(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		cfg  config.Config
		want model.PermissionMode
	}{
		{"PM-18_dispatch_claude_kind_runs_auto", testConfig(), model.PermissionAuto},
		{"PM-18_dispatch_endpoint_kind_runs_dontAsk", endpointConfig(), model.PermissionDontAsk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.cfg)
			h.start()
			h.startOwner("a1")
			h.assertStartedIn(RunID("a1", 1), tc.want)
		})
	}
	t.Run("PM-18_quota_fallback_to_an_endpoint_kind_runs_dontAsk", func(t *testing.T) {
		cfg := usageConfig(config.QuotaCandidate{Kind: kindEndpoint, Model: modelEndpoint})
		cfg.WorkerKinds[kindEndpoint] = endpointKind()
		cfg.Projects[0].Model = modelOpus
		h, u := usageHarness(t, cfg)
		now := h.clk.Now()
		week := now.Add(7 * 24 * time.Hour)
		u.set(kindCC, reading(10, now.Add(planReset), 10, week,
			quota.Window{Name: quota.WindowWeekly, UsedPct: 99, Model: modelOpus, ResetsAt: week}), nil)
		h.start()
		h.startOwner("a1")
		if got := h.task("a1"); got.ModelRule != RuleQuotaFallback {
			t.Fatalf("model rule = %q; want %s", got.ModelRule, RuleQuotaFallback)
		}
		h.assertStartedIn(RunID("a1", 1), model.PermissionDontAsk)
	})
	for _, tc := range []struct {
		name string
		kind string
		want model.PermissionMode
	}{
		{"PM-18_stacked_claude_run_runs_auto", kindCC, model.PermissionAuto},
		{"PM-18_stacked_endpoint_run_runs_dontAsk", kindEndpoint, model.PermissionDontAsk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newStackRig(t, func(p *config.Project) { p.WorkerKind = tc.kind })
			r.cfg.WorkerKinds[kindEndpoint] = endpointKind()
			run := r.stacked()
			r.stack(run.ID)
			r.assertStartedIn(run.ID, tc.want)
			r.onLoop(func(ctx context.Context) {
				if err := r.s.handOver(ctx, r.alpha(), run, "spent", model.RolloverStall, model.TaskPaused); err != nil {
					t.Errorf("handOver: %v", err)
				}
			})
			next := RunID("a2", 2)
			r.until(r.runIn(next, model.RunWorking))
			r.assertStartedIn(next, tc.want)
		})
	}
	t.Run("PM-18_opencode_takes_no_mode", func(t *testing.T) {
		if got := runPermission(config.WorkerKind{Runtime: config.RuntimeHerdr}, true); got != "" {
			t.Errorf("opencode mode = %q; want none", got)
		}
		if got := runPermission(config.WorkerKind{Runtime: config.RuntimeHerdr}, false); got != model.PermissionAuto {
			t.Errorf("claude mode = %q; want auto", got)
		}
	})
}

var errSettingsDisk = errors.New("settings disk full")

// settingsFails is a writer that fails on the settings file only.
func settingsFails(path string, data []byte, perm os.FileMode) error {
	if filepath.Base(path) == SettingsName {
		return errSettingsDisk
	}
	return atomicfile.WriteUnsynced(path, data, perm)
}

// TestUnwritableSettingsPM19 covers SCENARIOS PM-19: a run whose settings file cannot be written does not start.
func TestUnwritableSettingsPM19(t *testing.T) {
	parallel(t)
	t.Run("PM-19_prepare_fails", func(t *testing.T) {
		f := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL, Write: settingsFails}
		if _, err := f.Prepare(t.Context(), config.Project{}, remoteRun(), nil); !errors.Is(err, errSettingsDisk) {
			t.Fatalf("Prepare = %v; want the settings write error", err)
		}
	})
	t.Run("PM-19_the_run_fails_unstarted", func(t *testing.T) {
		h := newHarness(t, endpointConfig())
		h.files = Files{Dir: t.TempDir(), DaemonURL: "http://127.0.0.1:1", Write: settingsFails}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunFailed))
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d; want none", n)
		}
	})
}

// TestEndpointSettingsSamePermissionsPM19 covers SCENARIOS PM-19: an endpoint run's settings carry the same allow and
// deny lists as a Claude run's; the mode adds no rule.
func TestEndpointSettingsSamePermissionsPM19(t *testing.T) {
	cfg := endpointConfig()
	perms := func(kind string) permissions {
		t.Helper()
		f := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL, Kinds: cfg.WorkerKinds}
		p := config.Project{Name: projAlpha, WorkerKind: kind, Loop: config.LoopFanin,
			Permissions: config.Permissions{Allow: []string{"Bash(make check*)"}}}
		paths, err := f.Prepare(t.Context(), p, remoteRun(), nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(paths.Settings)
		if err != nil {
			t.Fatal(err)
		}
		var s claudeSettings
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s.Permissions
	}
	claude, endpoint := perms(kindCC), perms(kindEndpoint)
	if len(claude.Deny) == 0 {
		t.Fatal("a Claude run's settings deny nothing")
	}
	if diff := cmp.Diff(claude, endpoint); diff != "" {
		t.Errorf("permissions (-claude +endpoint):\n%s", diff)
	}
}
