package sched

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

const (
	kindEndpoint  = "local"
	modelEndpoint = "coder"
)

// endpointConfig is testConfig whose project alpha runs an endpoint kind.
func endpointConfig() config.Config {
	cfg := testConfig()
	cfg.WorkerKinds[kindEndpoint] = config.WorkerKind{Runtime: config.RuntimeHerdr, Models: []string{modelEndpoint},
		DefaultModel: modelEndpoint, Endpoint: &config.Endpoint{BaseURL: "http://127.0.0.1:8080",
			Models: map[string]string{modelEndpoint: "vendor/coder-1"}, ConfigDir: "/srv/fanin/claude-local"}}
	cfg.Projects[0].WorkerKind = kindEndpoint
	return cfg
}

// TestRunPermissionModePM18 covers SCENARIOS PM-18: a run starts in its kind's permission mode and stores it; a kind
// without an endpoint runs auto, as before (MC-13).
func TestRunPermissionModePM18(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		cfg  config.Config
		want model.PermissionMode
	}{
		{"PM-18_claude_kind_runs_auto", testConfig(), model.PermissionAuto},
		{"PM-18_endpoint_kind_runs_dontAsk", endpointConfig(), model.PermissionDontAsk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.cfg)
			h.start()
			h.addTask(ownerTask("a1"))
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			if got := h.rt.starts()[0].PermissionMode; got != tc.want {
				t.Errorf("spec permission mode = %q; want %q", got, tc.want)
			}
			if got := h.run(RunID("a1", 1)).PermissionMode; got != tc.want {
				t.Errorf("stored run permission mode = %q; want %q", got, tc.want)
			}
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
