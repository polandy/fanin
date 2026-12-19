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

const ptrMaintainSchedule = "/verify_run/maintain/schedule"

// TestLoadVerifyRunVF1 covers SCENARIOS VF-1: a project without verify_run is unchanged; one with it gets the
// schema defaults for what it leaves out.
func TestLoadVerifyRunVF1(t *testing.T) {
	t.Run("VF-1_defaults_and_absent_block", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + verifyRunSkillYAML}))
		alpha, beta := cfg.Projects[0], cfg.Projects[1]
		want := &VerifyRun{Skill: "verify-web", RequiredFor: []string{"**"}, Host: HostLocal, Timeout: Duration(30 * time.Minute),
			Maintain: VerifyMaintain{Schedule: "0 3 * * 1", OnMappedMerge: true, SetupTimeout: Duration(10 * time.Minute)}}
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
			Timeout: Duration(10 * time.Minute), Model: modelOpus, Maintain: VerifyMaintain{Schedule: "0 3 * * 1", OnMappedMerge: true, SetupTimeout: Duration(10 * time.Minute)}}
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
		for _, s := range []string{"verify_run:", "skill: verify-web", "required_for:", "- '**'", "timeout: 30m", "maintain:", "schedule: 0 3 * * 1", "on_mapped_merge: true"} {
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

// TestLoadVerifyMaintainVF29 covers SCENARIOS VF-29: verify_run.maintain defaults to a weekly run and merges on, takes
// a weekly cron or off, and refuses anything else with its pointer.
func TestLoadVerifyMaintainVF29(t *testing.T) {
	t.Run("VF-29_maintain_block_set_and_off", func(t *testing.T) {
		yaml := verifyRunSkillYAML + "  maintain:\n    schedule: 30 22 * * 7\n    on_mapped_merge: false\n" +
			"    setup: npm ci\n    setup_timeout: 5m\n"
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + yaml}))
		m := cfg.Projects[0].VerifyRun.Maintain
		want := VerifyMaintain{Schedule: "30 22 * * 7", OnMappedMerge: false, Setup: "npm ci", SetupTimeout: Duration(5 * time.Minute)}
		if diff := cmp.Diff(want, m); diff != "" {
			t.Errorf("maintain (-want +got):\n%s", diff)
		}
		w, ok, err := m.Weekly()
		if err != nil || !ok || w != (Weekly{Day: time.Sunday, Hour: 22, Minute: 30}) {
			t.Errorf("Weekly = %+v, %v, %v; want Sunday 22:30", w, ok, err)
		}
		cfg, _ = mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + verifyRunSkillYAML + "  maintain:\n    schedule: off\n"}))
		m = cfg.Projects[0].VerifyRun.Maintain
		if _, ok, err := m.Weekly(); ok || err != nil || !m.OnMappedMerge {
			t.Errorf("off: Weekly ok=%v err=%v, on_mapped_merge=%v; want off and merges on", ok, err, m.OnMappedMerge)
		}
	})
	t.Run("VF-29_bad_maintain_refused", func(t *testing.T) {
		for _, tc := range []struct {
			name, yaml string
			want       []string
		}{
			{"unknown_key", "  maintain:\n    colour: blue\n", []string{"/verify_run/maintain", unknownKey}},
			{"daily_cron", "  maintain:\n    schedule: 0 3 * * *\n", []string{ptrMaintainSchedule}},
			{"minute_out_of_range", "  maintain:\n    schedule: 60 3 * * 1\n", []string{ptrMaintainSchedule, ruleMaintainSchedule, "or off"}},
			{"hour_out_of_range", "  maintain:\n    schedule: 0 24 * * 1\n", []string{ptrMaintainSchedule, ruleMaintainSchedule}},
			{"VF-59_empty_setup", "  maintain:\n    setup: \"\"\n", []string{"/verify_run/maintain/setup"}},
			{"VF-59_bad_setup_timeout", "  maintain:\n    setup_timeout: later\n", []string{"/verify_run/maintain/setup_timeout"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + verifyRunSkillYAML + tc.yaml})))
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
	t.Run("VF-29_weekly_next_and_on", func(t *testing.T) {
		w := Weekly{Day: time.Monday, Hour: 3, Minute: 0}
		mon := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC) // a Monday
		for _, tc := range []struct {
			name     string
			from     time.Time
			wantNext time.Time
		}{
			{"before_on_the_day", mon.Add(-time.Hour), mon},
			{"at_the_time", mon, mon.AddDate(0, 0, 7)},
			{"later_in_the_week", mon.AddDate(0, 0, 3), mon.AddDate(0, 0, 7)},
			{"sunday_before", mon.Add(-25 * time.Hour), mon},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := w.Next(tc.from); !got.Equal(tc.wantNext) {
					t.Errorf("Next(%s) = %s, want %s", tc.from, got, tc.wantNext)
				}
			})
		}
		if !w.On(mon) || w.On(mon.Add(time.Minute)) || w.On(mon.AddDate(0, 0, 1)) {
			t.Errorf("On: want true only at Monday 03:00")
		}
		if _, _, err := (VerifyMaintain{Schedule: "nope"}).Weekly(); err == nil {
			t.Errorf("Weekly(nope): want an error")
		}
	})
}
