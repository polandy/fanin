package config

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/config/schema"
)

// guardBlock is alpha with an owner-path list, so a mode other than off has something to check.
func guardBlock(body string) string {
	return alphaYAML + ownerListKey + "  guard_check: " + body + "\n"
}

func loadAlpha(t *testing.T, alpha string) (Config, error) {
	t.Helper()
	return Load(writeTree(t, with(map[string]string{fileAlpha: alpha})))
}

// see SCENARIOS QL-48
func TestGuardCheckQL48(t *testing.T) {
	off := GuardCheck{Mode: GuardModeOff, Model: "opus", Timeout: Duration(15 * time.Minute)}
	t.Run("QL-48 a project without the block has mode off", func(t *testing.T) {
		for name, alpha := range map[string]string{
			"no_block": alphaYAML, "empty_block": alphaYAML + "gate:\n  guard_check: {}\n",
		} {
			cfg, err := loadAlpha(t, alpha)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if d := cmp.Diff(off, mustProject(t, cfg, "alpha").Gate.GuardCheck.Effective()); d != "" {
				t.Errorf("%s (-want +got):\n%s", name, d)
			}
		}
		if d := cmp.Diff(off, GuardCheck{}.Effective()); d != "" {
			t.Errorf("Effective of the zero block (-want +got):\n%s", d)
		}
	})
	t.Run("QL-48 the three modes load and config effective prints model and timeout", func(t *testing.T) {
		for _, mode := range []GuardMode{GuardModeOff, GuardModeShadow, GuardModeOn} {
			cfg, err := loadAlpha(t, guardBlock("{mode: "+string(mode)+"}"))
			if err != nil {
				t.Fatalf("%s: %v", mode, err)
			}
			eff, err := cfg.Effective("alpha", fakeSecrets{})
			if err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			if err := eff.WriteYAML(&out); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"guard_check:", "model: opus", "timeout: 15m0s"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("%s: effective config lacks %q:\n%s", mode, want, out.String())
				}
			}
			if got := mustProject(t, cfg, "alpha").Gate.GuardCheck.Effective().Mode; got != mode {
				t.Errorf("Mode = %q, want %q", got, mode)
			}
		}
		cfg, err := loadAlpha(t, guardBlock("{mode: shadow, model: "+modelSonnet+", timeout: 5m}"))
		if err != nil {
			t.Fatal(err)
		}
		want := GuardCheck{Mode: GuardModeShadow, Model: modelSonnet, Timeout: Duration(5 * time.Minute)}
		if d := cmp.Diff(want, mustProject(t, cfg, "alpha").Gate.GuardCheck); d != "" {
			t.Errorf("GuardCheck (-want +got):\n%s", d)
		}
	})
	t.Run("QL-48 guard paths are a list to check too", func(t *testing.T) {
		alpha := alphaYAML + qualityMirrorYAML + "  guard_paths: [Makefile]\ngate:\n  guard_check: {mode: on}\n"
		if _, err := loadAlpha(t, alpha); err != nil {
			t.Errorf("Load = %v, want nil", err)
		}
	})
	t.Run("QL-48 a change of the mode is a live change", func(t *testing.T) {
		old, _ := mustLoad(t, with(map[string]string{fileAlpha: guardBlock("{mode: off}")}))
		next := sameDir(t, old, with(map[string]string{fileAlpha: guardBlock("{mode: on}")}))
		want := []Change{{Key: "projects.alpha.gate", Class: ClassLive}}
		if d := cmp.Diff(want, Diff(old, next)); d != "" {
			t.Errorf("Diff (-want +got):\n%s", d)
		}
	})
}

// see SCENARIOS QL-49
func TestGuardCheckQL49(t *testing.T) {
	for _, tc := range []struct{ name, body, pointer string }{
		{"an_unknown_mode", "{mode: audit}", "/gate/guard_check/mode"},
		{"an_empty_model", "{mode: on, model: \"\"}", "/gate/guard_check/model"},
		{"a_bad_timeout", "{timeout: soon}", "/gate/guard_check/timeout"},
		{"an_unknown_key", "{modes: on}", "/gate/guard_check"},
	} {
		t.Run("QL-49 an unknown mode, an empty model or the block under defaults fails the load/"+tc.name, func(t *testing.T) {
			_, err := loadAlpha(t, guardBlock(tc.body))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.pointer) {
				t.Errorf("Load = %v, want ErrInvalid naming %s", err, tc.pointer)
			}
		})
	}
	t.Run("QL-49 an unknown mode, an empty model or the block under defaults fails the load/under_defaults", func(t *testing.T) {
		for _, block := range []string{"{mode: off}", "{}"} {
			_, err := Load(writeTree(t, with(map[string]string{
				fileFanin: faninYAML + "  gate:\n    guard_check: " + block + "\n",
			})))
			if !errors.Is(err, ErrGuardCheck) {
				t.Fatalf("%s: Load = %v, want ErrGuardCheck", block, err)
			}
			for _, want := range []string{fileFanin, "/defaults/gate/guard_check"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q, want it to name %q", err, want)
				}
			}
		}
		if _, err := Load(writeTree(t, with(map[string]string{
			fileFanin: faninYAML + "  gate:\n    review_parallel: false\n",
		}))); err != nil {
			t.Errorf("Load with another gate default = %v, want nil", err)
		}
	})
	t.Run("QL-49 the block under defaults fails the load with no project file", func(t *testing.T) {
		_, err := Load(writeTree(t, map[string]string{fileFanin: faninYAML + "  gate:\n    guard_check: {mode: on}\n"}))
		if !errors.Is(err, ErrGuardCheck) {
			t.Errorf("Load = %v, want ErrGuardCheck", err)
		}
	})
	t.Run("QL-49 mode on without a list and without guard paths fails the load", func(t *testing.T) {
		for _, mode := range []GuardMode{GuardModeShadow, GuardModeOn} {
			alpha := alphaYAML + qualityMirrorYAML + "gate:\n  guard_check: {mode: " + string(mode) + "}\n"
			_, err := loadAlpha(t, alpha)
			if !errors.Is(err, ErrGuardCheck) {
				t.Fatalf("%s: Load = %v, want ErrGuardCheck", mode, err)
			}
			for _, want := range []string{fileAlpha, "gate.guard_check.mode", "gate.owner_paths_file", "quality.guard_paths"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s: error %q, want it to name %q", mode, err, want)
				}
			}
		}
		if _, err := loadAlpha(t, alphaYAML+"gate:\n  guard_check: {mode: off}\n"); err != nil {
			t.Errorf("Load with mode off and no list = %v, want nil", err)
		}
	})
	t.Run("QL-49 the schema has no default for guard_check", func(t *testing.T) {
		raw, err := schema.FS.ReadFile(schemaSettings)
		if err != nil {
			t.Fatal(err)
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		block, ok := lookup(doc, "/$defs/settings/properties/gate/properties/guard_check")
		if !ok {
			t.Fatal("the schema has no gate.guard_check")
		}
		js, err := json.Marshal(block)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(js), `"mode"`) {
			t.Errorf("guard_check %s declares no mode", js)
		}
		if strings.Contains(string(js), `"default"`) {
			t.Errorf("guard_check %s holds a default; the values of a missing key live in guard_check.go", js)
		}
		duration, ok := lookup(doc, "/$defs/duration")
		if d, _ := duration.(map[string]any); !ok || d["default"] != nil {
			t.Errorf("$defs/duration %v, want it without a default: timeout refers to it", duration)
		}
	})
}
