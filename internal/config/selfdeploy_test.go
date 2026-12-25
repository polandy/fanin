package config

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const selfDeployYAML = "self_deploy:\n  project: alpha\n  command: systemd-run --user deploy-self.sh deploy\n"

// see SCENARIOS DP-12: self_deploy is off unless set; set, it names a project and a command, retry_after defaults
// to 20m, and it is restart-only.
func TestDP12SelfDeploy(t *testing.T) {
	t.Run("off_by_default", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.SelfDeploy != nil {
			t.Errorf("SelfDeploy = %+v, want nil", cfg.SelfDeploy)
		}
	})
	t.Run("set_with_default_retry", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML}))
		want := &SelfDeploy{Project: "alpha", Command: "systemd-run --user deploy-self.sh deploy",
			RetryAfter: Duration(20 * time.Minute)}
		if diff := cmp.Diff(want, cfg.SelfDeploy); diff != "" {
			t.Errorf("SelfDeploy (-want +got):\n%s", diff)
		}
	})
	t.Run("retry_after_is_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML + "  retry_after: 5m\n"}))
		if got := cfg.SelfDeploy.RetryAfter.Std(); got != 5*time.Minute {
			t.Errorf("RetryAfter = %v, want 5m", got)
		}
	})
	for _, tc := range []struct {
		name, yaml string
		words      []string
	}{
		{"unknown_project", strings.Replace(selfDeployYAML, "alpha", "gamma", 1),
			[]string{fileFanin, "/self_deploy/project", "gamma", ruleProjectKnown}},
		{"zero_retry", selfDeployYAML + "  retry_after: 0s\n", []string{fileFanin, "/self_deploy/retry_after", "pattern"}},
		{"no_command", "self_deploy:\n  project: alpha\n", []string{"command"}},
		{"stray_key", selfDeployYAML + "  colour: red\n", []string{unknownKey}},
	} {
		t.Run(tc.name+"_is_invalid", func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + tc.yaml})))
			if err == nil {
				t.Fatal("Load = nil, want an error")
			}
			if tc.name != "no_command" && tc.name != "stray_key" && !errors.Is(err, ErrInvalid) {
				t.Errorf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range tc.words {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
	t.Run("restart_only", func(t *testing.T) {
		old, _ := mustLoad(t, baseTree())
		next := sameDir(t, old, with(map[string]string{fileFanin: faninYAML + selfDeployYAML}))
		if diff := cmp.Diff([]Change{{Key: "self_deploy", Class: ClassRestart}}, Diff(old, next)); diff != "" {
			t.Error(diff)
		}
		if got := KeepRestartOnly(next, old); got.SelfDeploy != nil {
			t.Errorf("KeepRestartOnly kept self_deploy = %+v, want the old nil", got.SelfDeploy)
		}
	})
}
