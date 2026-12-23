package config

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const qualityMirrorYAML = "quality:\n  mirror: make ci\n"

// TestLoadQualityQL1 covers SCENARIOS QL-1: a project without quality is unchanged; one with it gets the schema
// defaults for what it leaves out.
func TestLoadQualityQL1(t *testing.T) {
	t.Run("QL-1_defaults_and_absent_block", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + qualityMirrorYAML}))
		want := &Quality{Mirror: "make ci", PromoteAfter: 2, AutoTaskLimit: 3, LessonDecayWeeks: 8,
			LessonBudgetBytes: 2048}
		if diff := cmp.Diff(want, cfg.Projects[0].Quality); diff != "" {
			t.Errorf("quality (-want +got):\n%s", diff)
		}
		if cfg.Projects[1].Quality != nil {
			t.Errorf("beta quality = %+v, want none", cfg.Projects[1].Quality)
		}
		full := alphaYAML + "quality:\n  preset: [go, shell]\n  mirror: make ci\n  report: quality-report\n" +
			"  api_paths: [pkg/**]\n  guard_paths: [Makefile, quality/**]\n  promote_after: 4\n" +
			"  nightly: [mutation, formal]\n  auto_task_limit: 5\n  lesson_decay_weeks: 4\n  lesson_budget_bytes: 512\n"
		cfg, _ = mustLoad(t, with(map[string]string{fileAlpha: full}))
		want = &Quality{Preset: []string{"go", "shell"}, Mirror: "make ci", Report: "quality-report",
			APIPaths: []string{"pkg/**"}, GuardPaths: []string{"Makefile", "quality/**"}, PromoteAfter: 4,
			Nightly: []string{"mutation", "formal"}, AutoTaskLimit: 5, LessonDecayWeeks: 4,
			LessonBudgetBytes: 512}
		if diff := cmp.Diff(want, cfg.Projects[0].Quality); diff != "" {
			t.Errorf("full quality (-want +got):\n%s", diff)
		}
	})
}

// TestLoadQualityRefusedQL2 covers SCENARIOS QL-2: an unknown key or a bad value under quality is a config error
// that names its pointer.
func TestLoadQualityRefusedQL2(t *testing.T) {
	t.Run("QL-2_bad_block_refused", func(t *testing.T) {
		for _, tc := range []struct {
			name, yaml string
			want       []string
		}{
			{"unknown_quality_key", qualityMirrorYAML + "  colour: blue\n", []string{"/quality", unknownKey}},
			{"no_mirror", "quality:\n  report: r\n", []string{"/quality", "mirror", "guard_paths"}},
			{"empty_guard_paths_alone", "quality:\n  guard_paths: []\n", []string{"/quality", "guard_paths"}},
			{"empty_mirror", "quality:\n  mirror: \"\"\n", []string{"/quality/mirror"}},
			{"unknown_preset", qualityMirrorYAML + "  preset: [cobol]\n", []string{"/quality/preset/0"}},
			{"unknown_nightly", qualityMirrorYAML + "  nightly: [fuzz]\n", []string{"/quality/nightly/0"}},
			{"bad_report", qualityMirrorYAML + "  report: ../x\n", []string{"/quality/report"}},
			{"promote_after_zero", qualityMirrorYAML + "  promote_after: 0\n", []string{"/quality/promote_after"}},
			{"auto_task_limit_zero", qualityMirrorYAML + "  auto_task_limit: 0\n", []string{"/quality/auto_task_limit"}},
			{"lesson_decay_weeks_zero", qualityMirrorYAML + "  lesson_decay_weeks: 0\n", []string{"/quality/lesson_decay_weeks"}},
			{"lesson_budget_too_small", qualityMirrorYAML + "  lesson_budget_bytes: 100\n", []string{"/quality/lesson_budget_bytes"}},
			{"lesson_budget_too_big", qualityMirrorYAML + "  lesson_budget_bytes: 20000\n", []string{"/quality/lesson_budget_bytes"}},
			{"duplicate_guard_path", qualityMirrorYAML + "  guard_paths: [a, a]\n", []string{"/quality/guard_paths"}},
			{"quality_not_a_default", "", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				files := with(map[string]string{fileAlpha: alphaYAML + tc.yaml})
				if tc.want == nil {
					files = with(map[string]string{fileFanin: faninYAML + "  quality:\n    mirror: make ci\n"})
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

// TestLoadQualityGuardOnlyQL41 covers SCENARIOS QL-41: guard_paths without mirror loads with the defaults.
func TestLoadQualityGuardOnlyQL41(t *testing.T) {
	t.Run("QL-41_guard_paths_without_mirror", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "quality:\n  guard_paths: [Makefile]\n"}))
		want := &Quality{GuardPaths: []string{"Makefile"}, PromoteAfter: 2, AutoTaskLimit: 3, LessonDecayWeeks: 8,
			LessonBudgetBytes: 2048}
		if diff := cmp.Diff(want, cfg.Projects[0].Quality); diff != "" {
			t.Errorf("quality (-want +got):\n%s", diff)
		}
	})
}

// TestEffectiveQualityQL3 covers SCENARIOS QL-3: config effective shows the block with its defaults, and nothing
// for a project without it.
func TestEffectiveQualityQL3(t *testing.T) {
	t.Run("QL-3_effective_shows_block", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + qualityMirrorYAML}))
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
		for _, s := range []string{"quality:", "mirror: make ci", "promote_after: 2", "auto_task_limit: 3",
			"lesson_decay_weeks: 8", "lesson_budget_bytes: 2048"} {
			if !strings.Contains(out, s) {
				t.Errorf("alpha dump lacks %q:\n%s", s, out)
			}
		}
		if strings.Contains(dump("beta"), "quality") {
			t.Errorf("beta dump shows quality")
		}
	})
}
