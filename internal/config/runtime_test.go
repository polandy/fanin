package config

import (
	"errors"
	"strings"
	"testing"
)

// TestLoadWorkerRuntimeHC17 covers SCENARIOS HC-17: worker_runtime picks the terminal runtime per project, herdr
// by default, and an opencode kind or fallback under hc is refused.
func TestLoadWorkerRuntimeHC17(t *testing.T) {
	noFallback := strings.Replace(alphaYAML, "fallback: opencode\n", "", 1)
	t.Run("HC-17_default_is_herdr", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		for _, p := range cfg.Projects {
			if p.WorkerRuntime != WorkerRuntimeHerdr {
				t.Errorf("%s worker_runtime = %q, want %q", p.Name, p.WorkerRuntime, WorkerRuntimeHerdr)
			}
		}
	})
	t.Run("HC-17_project_picks_hc", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: noFallback + "worker_runtime: hc\n"}))
		if p, _ := cfg.Project(projAlpha); p.WorkerRuntime != WorkerRuntimeHC {
			t.Errorf("alpha worker_runtime = %q, want %q", p.WorkerRuntime, WorkerRuntimeHC)
		}
	})
	t.Run("HC-17_daemon_default_applies", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "  worker_runtime: hc\n",
			fileAlpha: noFallback, "projects/beta.yaml": strings.Replace(betaYAML, "worker_kind: opencode",
				"worker_kind: claude", 1)}))
		for _, p := range cfg.Projects {
			if p.WorkerRuntime != WorkerRuntimeHC {
				t.Errorf("%s worker_runtime = %q, want %q", p.Name, p.WorkerRuntime, WorkerRuntimeHC)
			}
		}
	})
	for _, tc := range []struct {
		name  string
		edits map[string]string
		file  string
		want  []string
	}{
		{"HC-17_unknown_runtime", map[string]string{fileAlpha: noFallback + "worker_runtime: tmux\n"}, fileAlpha,
			[]string{"/worker_runtime"}},
		{"HC-17_opencode_fallback_under_hc", map[string]string{fileAlpha: alphaYAML + "worker_runtime: hc\n"},
			fileAlpha, []string{"/fallback", `"opencode"`, ruleRuntimeKind}},
		{"HC-17_opencode_kind_under_hc", map[string]string{"projects/beta.yaml": betaYAML + "worker_runtime: hc\n"},
			"beta.yaml", []string{"/worker_kind", `"opencode"`, ruleRuntimeKind, "herdr"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(tc.edits)))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load: %v, want ErrInvalid", err)
			}
			for _, s := range append([]string{tc.file}, tc.want...) {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not name %q", err, s)
				}
			}
		})
	}
}
