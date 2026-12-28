package sched

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

const repoRulesText = `{"env":{"A":"1"},"permissions":{"allow":["Bash(x)"],"deny":["Read(./.env)"],"ask":["Bash(make *)"]}}`

const sandboxText = `{"sandbox":{"enabled":true,"filesystem":{"denyRead":["./.env"]}}}`

// writeRepoSettings writes the project settings of the repository at dir.
func writeRepoSettings(t *testing.T, dir, text string) {
	t.Helper()
	p := filepath.Join(dir, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// decodeSettings fails unless data is a run's settings file.
func decodeSettings(t *testing.T, data []byte) claudeSettings {
	t.Helper()
	var s claudeSettings
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// withRules is s with the rules of repoRulesText after its own.
func withRules(s claudeSettings) claudeSettings {
	s.Permissions.Deny = append(slices.Clone(s.Permissions.Deny), "Read(./.env)")
	s.Permissions.Ask = []string{"Bash(make *)"}
	return s
}

// see SCENARIOS MC-23
func TestCarryRulesLocal(t *testing.T) {
	f := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL}
	p := config.Project{Permissions: config.Permissions{Allow: []string{"Bash(go test *)"}}}
	paths, err := f.Prepare(t.Context(), p, remoteRun(), map[string]string{"B": "2"})
	if err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		data, err := os.ReadFile(paths.Settings)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before, tree := read(), t.TempDir()
	if err := f.CarryRules(t.Context(), p, testRunIDRem, tree); err != nil || string(read()) != string(before) {
		t.Errorf("CarryRules without rules = %v, want the settings unchanged", err)
	}
	writeRepoSettings(t, tree, repoRulesText)
	if err := f.CarryRules(t.Context(), p, testRunIDRem, tree); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(withRules(decodeSettings(t, before)), decodeSettings(t, read())); diff != "" {
		t.Errorf("settings (-want +got):\n%s", diff)
	}
	if err := f.CarryRules(t.Context(), p, "no-such-run", tree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("CarryRules without a settings file = %v, want an error", err)
	}
}

// see SCENARIOS GD-3, MC-23
func TestSettingsWithoutAnAllowlistKeepTheirDenials(t *testing.T) {
	paths, err := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL}.Prepare(t.Context(), config.Project{}, remoteRun(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Permissions map[string]json.RawMessage `json:"permissions"`
	}
	readJSONFile(t, paths.Settings, &got)
	for _, list := range []string{"allow", "deny"} {
		if raw := got.Permissions[list]; !strings.HasPrefix(string(raw), "[") {
			t.Errorf("GD-3: permissions.%s = %s, want a list: claude ignores the whole block otherwise", list, raw)
		}
	}
}

// rulesHost is a fakeHost whose repository has text as its project settings.
type rulesHost struct {
	*fakeHost
	tree, text string
}

func (h rulesHost) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	switch file := cmd.Argv[len(cmd.Argv)-1]; {
	case file == h.tree+"/.claude/settings.json":
		return runtime.Result{Stdout: []byte(h.text)}, nil
	case strings.HasPrefix(file, h.tree) || strings.Contains(file, ".git"):
		return runtime.Result{}, &runtime.ExitError{Code: 66}
	}
	return h.fakeHost.Run(ctx, cmd)
}

func (h rulesHost) ReadFile(_ context.Context, path string) ([]byte, bool, error) {
	w, ok := h.writes[path]
	return w.data, ok, nil
}

// see SCENARIOS MC-23
func TestCarryRulesRemote(t *testing.T) {
	h := rulesHost{&fakeHost{}, "/srv/wt", repoRulesText}
	f, p := remoteFiles(t, h.fakeHost)
	remote := f.Remotes[testRemote]
	remote.FS = h
	f.Remotes[testRemote] = remote
	if err := f.CarryRules(t.Context(), p, testRunIDRem, h.tree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("CarryRules without a settings file = %v, want an error", err)
	}
	paths, err := f.Prepare(t.Context(), p, remoteRun(), nil)
	if err != nil {
		t.Fatal(err)
	}
	before := decodeSettings(t, h.writes[paths.Settings].data)
	if err := f.CarryRules(t.Context(), p, testRunIDRem, h.tree); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(withRules(before), decodeSettings(t, h.writes[paths.Settings].data)); diff != "" {
		t.Errorf("settings on the host (-want +got):\n%s", diff)
	}
	h.text = sandboxText
	remote.FS = h
	f.Remotes[testRemote] = remote
	if err := f.CarryRules(t.Context(), p, testRunIDRem, h.tree); !errors.Is(err, runtime.ErrRepoRules) ||
		!strings.Contains(err.Error(), h.tree+"/.claude/settings.json: sandbox ") {
		t.Errorf("CarryRules with a sandbox = %v, want ErrRepoRules naming the file and the key", err)
	}
	h.runErr = errors.New("host gone")
	if err := f.CarryRules(t.Context(), p, testRunIDRem, "/srv/other"); !errors.Is(err, h.runErr) {
		t.Errorf("CarryRules on a lost host = %v, want its error", err)
	}
	p.Host = hostUnlisted
	if err := f.CarryRules(t.Context(), p, testRunIDRem, h.tree); !errors.Is(err, ErrNoRemoteHost) {
		t.Errorf("CarryRules on an unknown host = %v, want ErrNoRemoteHost", err)
	}
}

// see SCENARIOS MC-25, MC-23
func TestLaunchCarriesTheRepositoryRules(t *testing.T) {
	parallel(t)
	launch := func(t *testing.T, text string, endpoint bool, want model.RunState) *harness {
		t.Helper()
		cfg := testConfig()
		if endpoint {
			cfg = withEndpoint(cfg)
			cfg.Projects[0].WorkerKind = kindLocal
		}
		cfg.Projects[0].WorktreeDir = t.TempDir()
		task := model.Task{ID: "a1", Title: titleLoop, Shape: model.ShapeAnalysis, OwnerTask: true}
		tree, _ := treeOf(cfg.Projects[0], task, "")
		writeRepoSettings(t, tree.Path, text)
		h := newHarness(t, cfg)
		h.start()
		h.addTask(task)
		h.until(h.runIn(RunID("a1", 1), want))
		return h
	}
	denied := func(t *testing.T, h *harness) bool {
		t.Helper()
		data, err := os.ReadFile(h.rt.starts()[0].Settings)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(decodeSettings(t, data).Permissions.Deny, "Read(./.env)")
	}
	t.Run("MC-23_an_endpoint_run_gets_them_before_its_start", func(t *testing.T) {
		h := launch(t, repoRulesText, true, model.RunWorking)
		if !denied(t, h) {
			t.Error("the settings lack the repository's deny rule")
		}
		h.assertStartedIn(RunID("a1", 1), model.PermissionDontAsk) // PM-20: the unasked hook survives the rewrite
	})
	t.Run("MC-23_a_sandbox_fails_the_run_with_the_reason", func(t *testing.T) {
		h := launch(t, sandboxText, true, model.RunFailed)
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.events("a1", model.EventTaskState); !strings.Contains(got[len(got)-1], "settings.json: sandbox ") {
			t.Errorf("task detail = %q, want the file and the key", got[len(got)-1])
		}
	})
	t.Run("MC-23_a_broken_file_fails_the_run", func(t *testing.T) {
		if n := len(launch(t, "{", true, model.RunFailed).rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
	t.Run("MC-25_any_other_run_leaves_them_to_claude", func(t *testing.T) {
		launch(t, sandboxText, false, model.RunWorking)
		if denied(t, launch(t, repoRulesText, false, model.RunWorking)) {
			t.Error("the settings repeat the repository's deny rule")
		}
	})
}
