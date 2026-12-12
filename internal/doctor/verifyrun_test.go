package doctor_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
)

const (
	verifyAlpha = "path: /r/alpha\nhost: local\nforge: github\nbase: main\nmax_parallel: 1\nverify_run:\n  skill: verify-web\n"
	lsTreeAlpha = "git -C /r/alpha ls-tree"
)

const lsTreeVerifyWeb = "040000 tree abc\t.claude/skills/verify-web\n"

func withVerifyRun(files map[string]string) { files["projects/alpha.yaml"] = verifyAlpha }

// TestDoctorVerifySkillVF5 covers SCENARIOS VF-5: the skill dir must exist on the base branch, else FAIL.
func TestDoctorVerifySkillVF5(t *testing.T) {
	t.Run("VF-5_verify_skill_row", func(t *testing.T) {
		t.Run("present", func(t *testing.T) {
			r := healthy()
			r.answers[lsTreeAlpha] = lsTreeVerifyWeb
			row := find(t, run(t, writeConfig(t, withVerifyRun), r, env), doctor.CheckVerifySkill, projAlpha)
			if row.Status != doctor.OK {
				t.Errorf("row = %+v, want ok", row)
			}
		})
		t.Run("missing_on_the_base_branch", func(t *testing.T) {
			r := healthy()
			r.answers[lsTreeAlpha] = ""
			row := find(t, run(t, writeConfig(t, withVerifyRun), r, env), doctor.CheckVerifySkill, projAlpha)
			if row.Status != doctor.Fail {
				t.Fatalf("row = %+v, want FAIL", row)
			}
			for _, w := range []string{"verify-web", "origin/main", ".claude/skills/verify-web"} {
				if !strings.Contains(row.Detail, w) {
					t.Errorf("detail %q lacks %q", row.Detail, w)
				}
			}
		})
		t.Run("git_unreadable_fails_closed", func(t *testing.T) {
			r := healthy()
			r.fails = map[string]error{lsTreeAlpha: errors.New("fatal: not a git repository")}
			row := find(t, run(t, writeConfig(t, withVerifyRun), r, env), doctor.CheckVerifySkill, projAlpha)
			if row.Status != doctor.Fail || !strings.Contains(row.Detail, "not a git repository") {
				t.Errorf("row = %+v, want FAIL with the git error", row)
			}
		})
		t.Run("no_block_no_row", func(t *testing.T) {
			for _, row := range run(t, writeConfig(t, nil), healthy(), env) {
				if row.Check == doctor.CheckVerifySkill || row.Check == doctor.CheckVerifyHost {
					t.Errorf("unexpected row %+v for a project without verify_run", row)
				}
			}
		})
	})
}

// TestDoctorVerifyHostVF6 covers SCENARIOS VF-6: the verify host is local and its checkout exists.
func TestDoctorVerifyHostVF6(t *testing.T) {
	t.Run("VF-6_verify_host_row", func(t *testing.T) {
		r := healthy()
		r.answers[lsTreeAlpha] = lsTreeVerifyWeb
		res := run(t, writeConfig(t, withVerifyRun), r, env)
		row := find(t, res, doctor.CheckVerifyHost, projAlpha)
		if row.Status != doctor.Fail || !strings.Contains(row.Detail, "/r/alpha") {
			t.Errorf("row = %+v, want FAIL naming the missing checkout /r/alpha", row)
		}
		dir := t.TempDir()
		r = healthy()
		r.answers["git -C "+dir+" ls-tree"] = lsTreeVerifyWeb
		r.answers["git -C "+dir+" remote"] = "git@github.com:acme/alpha.git\n"
		cfg := writeConfig(t, func(f map[string]string) {
			f["projects/alpha.yaml"] = strings.Replace(verifyAlpha, "/r/alpha", dir, 1)
		})
		row = find(t, run(t, cfg, r, env), doctor.CheckVerifyHost, projAlpha)
		if row.Status != doctor.OK || !strings.Contains(row.Detail, "local") {
			t.Errorf("row = %+v, want ok on local", row)
		}
	})
}

const (
	lsTreeAll  = "git -C /r/alpha ls-tree -r"
	showUI     = "git -C /r/alpha show origin/main:.claude/skills/verify-web/features/ui.md"
	showOld    = "git -C /r/alpha show origin/main:.claude/skills/verify-web/features/old.md"
	uiFile     = "---\nname: ui\npaths:\n  - internal/ui/**\n---\nbody\n"
	oldFile    = "---\nname: old\npaths:\n  - internal/gone/**\n---\nbody\n"
	treeFeat   = ".claude/skills/verify-web/features/ui.md\n.claude/skills/verify-web/features/old.md\ninternal/ui/page.go\n"
	featureRow = doctor.CheckFeatureMap
)

// TestDoctorFeatureMapVF44 covers SCENARIOS VF-44: a feature file whose paths match no file of the repo is a stale
// map (WARN); an unreadable map is a FAIL.
func TestDoctorFeatureMapVF44(t *testing.T) {
	answer := func(r *fakeRunner, tree string) {
		r.answers[lsTreeAll] = tree
		r.answers[showUI] = uiFile
		r.answers[showOld] = oldFile
	}
	t.Run("VF-44_stale_feature_warns", func(t *testing.T) {
		r := healthy()
		answer(r, treeFeat)
		row := find(t, run(t, writeConfig(t, withVerifyRun), r, env), featureRow, projAlpha)
		if row.Status != doctor.Warn || !strings.Contains(row.Detail, "old") || strings.Contains(row.Detail, "ui,") {
			t.Errorf("row = %+v, want WARN naming old", row)
		}
	})
	t.Run("VF-44_every_feature_matches_is_ok", func(t *testing.T) {
		r := healthy()
		answer(r, treeFeat+"internal/gone/x.go\n")
		row := find(t, run(t, writeConfig(t, withVerifyRun), r, env), featureRow, projAlpha)
		if row.Status != doctor.OK {
			t.Errorf("row = %+v, want ok", row)
		}
	})
	t.Run("VF-44_unreadable_map_fails_closed", func(t *testing.T) {
		for name, mutate := range map[string]func(r *fakeRunner){
			"git_fails":       func(r *fakeRunner) { r.fails = map[string]error{lsTreeAll: errors.New("fatal: bad ref")} },
			"no_feature":      func(r *fakeRunner) { answer(r, "internal/ui/page.go\n") },
			"show_fails":      func(r *fakeRunner) { answer(r, treeFeat); r.fails = map[string]error{showUI: errors.New("boom")} },
			"bad_frontmatter": func(r *fakeRunner) { answer(r, treeFeat); r.answers[showUI] = "no fence\n" },
		} {
			t.Run(name, func(t *testing.T) {
				r := healthy()
				mutate(r)
				row := find(t, run(t, writeConfig(t, withVerifyRun), r, env), featureRow, projAlpha)
				if row.Status != doctor.Fail {
					t.Errorf("row = %+v, want FAIL", row)
				}
			})
		}
	})
	t.Run("VF-44_no_block_no_row", func(t *testing.T) {
		for _, row := range run(t, writeConfig(t, nil), healthy(), env) {
			if row.Check == featureRow {
				t.Errorf("unexpected row %+v for a project without verify_run", row)
			}
		}
	})
}
