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

func withVerifyRun(files map[string]string) { files["projects/alpha.yaml"] = verifyAlpha }

// TestDoctorVerifySkillVF5 covers SCENARIOS VF-5: the skill dir must exist on the base branch, else FAIL.
func TestDoctorVerifySkillVF5(t *testing.T) {
	t.Run("VF-5_verify_skill_row", func(t *testing.T) {
		t.Run("present", func(t *testing.T) {
			r := healthy()
			r.answers[lsTreeAlpha] = "040000 tree abc\t.claude/skills/verify-web\n"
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
		r.answers[lsTreeAlpha] = "040000 tree abc\t.claude/skills/verify-web\n"
		res := run(t, writeConfig(t, withVerifyRun), r, env)
		row := find(t, res, doctor.CheckVerifyHost, projAlpha)
		if row.Status != doctor.Fail || !strings.Contains(row.Detail, "/r/alpha") {
			t.Errorf("row = %+v, want FAIL naming the missing checkout /r/alpha", row)
		}
		dir := t.TempDir()
		r = healthy()
		r.answers["git -C "+dir+" ls-tree"] = "040000 tree abc\t.claude/skills/verify-web\n"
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
