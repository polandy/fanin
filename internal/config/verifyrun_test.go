package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const verifyRunSkillYAML = "verify_run:\n  skill: verify-web\n"

// TestLoadVerifyRunVF1 covers SCENARIOS VF-1: a project without verify_run is unchanged; one with it gets the
// schema defaults for what it leaves out.
func TestLoadVerifyRunVF1(t *testing.T) {
	t.Run("VF-1_defaults_and_absent_block", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + verifyRunSkillYAML}))
		alpha, beta := cfg.Projects[0], cfg.Projects[1]
		want := &VerifyRun{Skill: "verify-web", RequiredFor: []string{"**"}, Host: HostLocal, Timeout: Duration(30 * time.Minute)}
		if diff := cmp.Diff(want, alpha.VerifyRun); diff != "" {
			t.Errorf("verify_run (-want +got):\n%s", diff)
		}
		if beta.VerifyRun != nil {
			t.Errorf("beta verify_run = %+v, want none", beta.VerifyRun)
		}
		full := alphaYAML + "verify_run:\n  skill: verify-web\n  required_for: [web/**, api/*.go]\n  host: local\n" +
			"  timeout: 10m\n  model: opus\n"
		cfg, _ = mustLoad(t, with(map[string]string{fileAlpha: full}))
		want = &VerifyRun{Skill: "verify-web", RequiredFor: []string{"web/**", "api/*.go"}, Host: HostLocal,
			Timeout: Duration(10 * time.Minute), Model: modelOpus}
		if diff := cmp.Diff(want, cfg.Projects[0].VerifyRun); diff != "" {
			t.Errorf("full verify_run (-want +got):\n%s", diff)
		}
		if len(cfg.Projects[0].Verify) != 0 {
			t.Errorf("verify steps = %+v, want the step list untouched", cfg.Projects[0].Verify)
		}
	})
}

// TestLoadVerifyRunRefusedVF2 covers SCENARIOS VF-2: an unknown key or a bad value under verify_run is a config
// error that names its pointer.
func TestLoadVerifyRunRefusedVF2(t *testing.T) {
	t.Run("VF-2_bad_block_refused", func(t *testing.T) {
		for _, tc := range []struct {
			name, yaml string
			want       []string
		}{
			{"unknown_key", verifyRunSkillYAML + "  colour: blue\n", []string{"/verify_run", unknownKey}},
			{"no_skill", "verify_run:\n  timeout: 5m\n", []string{"/verify_run", "skill"}},
			{"bad_skill", "verify_run:\n  skill: ../x\n", []string{"/verify_run/skill"}},
			{"bad_timeout", verifyRunSkillYAML + "  timeout: later\n", []string{"/verify_run/timeout", "later"}},
			{"empty_required_for", verifyRunSkillYAML + "  required_for: []\n", []string{"/verify_run/required_for"}},
			{"bad_glob", verifyRunSkillYAML + "  required_for: [\"docs/[\"]\n",
				[]string{"/verify_run/required_for/0", ruleGlob}},
			{"verify_run_not_a_default", "", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				files := with(map[string]string{fileAlpha: alphaYAML + tc.yaml})
				if tc.want == nil {
					files = with(map[string]string{fileFanin: faninYAML + "  verify_run:\n    skill: verify-web\n"})
					tc.want = []string{ptrDefaults}
				}
				_, err := Load(writeTree(t, files))
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("Load: %v, want ErrInvalid", err)
				}
				for _, w := range tc.want {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q lacks %q", err, w)
					}
				}
			})
		}
	})
}

// TestLoadVerifyRunRemoteHostVF3 covers SCENARIOS VF-3: verify_run.host must be local; a remote host is refused
// with the key, the value and the fix.
func TestLoadVerifyRunRemoteHostVF3(t *testing.T) {
	t.Run("VF-3_remote_host_refused", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + verifyRunSkillYAML + "  host: host-a\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load: %v, want ErrInvalid", err)
		}
		for _, w := range []string{"/verify_run/host", `"host-a"`, ruleVerifyHost, HostLocal} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("error %q lacks %q", err, w)
			}
		}
		_, err = Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + verifyRunSkillYAML + "  host: nowhere\n"})))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `"nowhere"`) {
			t.Fatalf("Load: %v, want ErrInvalid naming nowhere", err)
		}
	})
}

// TestEffectiveVerifyRunVF4 covers SCENARIOS VF-4: config effective shows the block with its defaults, and
// nothing for a project without it.
func TestEffectiveVerifyRunVF4(t *testing.T) {
	t.Run("VF-4_effective_shows_block", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + verifyRunSkillYAML}))
		dump := func(name string) string {
			eff, err := cfg.Effective(name, fakeSecrets{})
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := eff.WriteYAML(&buf); err != nil {
				t.Fatal(err)
			}
			return buf.String()
		}
		out := dump("alpha")
		for _, s := range []string{"verify_run:", "skill: verify-web", "required_for:", "- '**'", "timeout: 30m"} {
			if !strings.Contains(out, s) {
				t.Errorf("alpha dump lacks %q:\n%s", s, out)
			}
		}
		if strings.Contains(dump("beta"), "verify_run") {
			t.Errorf("beta dump shows verify_run")
		}
	})
}

// TestSchemaVerifyRunVF1 covers SCENARIOS VF-1: the embedded schema describes verify_run.
func TestSchemaVerifyRun(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "schema", "project.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"`+keyVerifyRun+`"`) {
		t.Errorf("project.schema.json has no %q property", keyVerifyRun)
	}
}
