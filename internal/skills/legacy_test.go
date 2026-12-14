package skills_test

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/skills"
)

const legacyExclude = "/.claude/skills/create-verify-skill/\n/.claude/skills/maintain-verify-skill/\n" +
	"/.claude/skills/create-formal-verification-skill/\n*.swp\n"

// legacyTree is a worktree whose git dir is dir/gitdir, holding an info/exclude with fanin's old lines.
func legacyTree(t *testing.T) (wt, exclude string) {
	t.Helper()
	wt = filepath.Join(t.TempDir(), "wt")
	exclude = filepath.Join(filepath.Dir(wt), "gitdir", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exclude, []byte(legacyExclude), 0o644); err != nil {
		t.Fatal(err)
	}
	return wt, exclude
}

func legacySkill(t *testing.T, wt, name, text string) string {
	t.Helper()
	dir := filepath.Join(wt, ".claude", "skills", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func gitIn(wt string, args ...string) []string { return append([]string{"git", "-C", wt}, args...) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// see SCENARIOS VF-58: a legacy in-worktree copy equal to the embedded text goes, and info/exclude loses its lines once.
func TestVF58RemoveLegacyCopyOnResume(t *testing.T) {
	wt, exclude := legacyTree(t)
	text, err := skills.Text(skills.MaintainVerify)
	if err != nil {
		t.Fatal(err)
	}
	dir := legacySkill(t, wt, skills.MaintainVerify, string(text))
	for run := range 2 {
		r := testutil.NewRecordingRunner(t)
		if run == 0 {
			r.Expect(gitIn(wt, "ls-files", "--", ".claude/skills/"+skills.MaintainVerify), testutil.Reply{})
		}
		r.Expect(gitIn(wt, "rev-parse", "--git-path", "info/exclude"), testutil.Reply{Stdout: exclude + "\n"})
		if err := skills.RemoveLegacy(t.Context(), r, slog.Default(), wt); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		r.Done()
		if exists(dir) {
			t.Errorf("run %d: %s still exists", run, dir)
		}
		got, _ := os.ReadFile(exclude)
		if string(got) != "*.swp\n" {
			t.Errorf("run %d: exclude = %q, want only the foreign line", run, got)
		}
	}
}

// see SCENARIOS VF-58: a tracked or an edited same-name skill is kept and logged; its exclude line stays only when untracked.
func TestVF58KeepTrackedAndEditedCopies(t *testing.T) {
	text, _ := skills.Text(skills.CreateVerify)
	for name, tc := range map[string]struct {
		body        string
		tracked     bool
		wantExclude bool
	}{
		"tracked":         {body: string(text), tracked: true},
		"edited":          {body: "my own skill\n", wantExclude: true},
		"tracked_edited":  {body: "mine\n", tracked: true},
		"equal_untracked": {body: string(text)},
	} {
		t.Run(name, func(t *testing.T) {
			wt, exclude := legacyTree(t)
			dir := legacySkill(t, wt, skills.CreateVerify, tc.body)
			out := ""
			if tc.tracked {
				out = ".claude/skills/" + skills.CreateVerify + "/SKILL.md\n"
			}
			r := testutil.NewRecordingRunner(t)
			r.Expect(gitIn(wt, "ls-files", "--", ".claude/skills/"+skills.CreateVerify), testutil.Reply{Stdout: out})
			r.Expect(gitIn(wt, "rev-parse", "--git-path", "info/exclude"), testutil.Reply{Stdout: exclude + "\n"})
			var buf bytes.Buffer
			if err := skills.RemoveLegacy(t.Context(), r, slog.New(slog.NewTextHandler(&buf, nil)), wt); err != nil {
				t.Fatal(err)
			}
			r.Done()
			wantKept := tc.tracked || tc.body != string(text)
			if exists(dir) != wantKept {
				t.Errorf("exists(%s) = %v, want %v", dir, exists(dir), wantKept)
			}
			if wantKept != strings.Contains(buf.String(), "keeping") {
				t.Errorf("log = %q, want a line naming the kept skill: %v", buf.String(), wantKept)
			}
			got, _ := os.ReadFile(exclude)
			if has := strings.Contains(string(got), "/.claude/skills/create-verify-skill/"); has != tc.wantExclude {
				t.Errorf("exclude = %q, create-verify line kept = %v, want %v", got, has, tc.wantExclude)
			}
		})
	}
}

// see SCENARIOS VF-58: a worktree without legacy copies and without an exclude file is left alone; a git failure is an error.
func TestVF58NothingToRemoveAndGitFailure(t *testing.T) {
	wt := filepath.Join(t.TempDir(), "wt")
	missing := filepath.Join(filepath.Dir(wt), "info", "exclude")
	r := testutil.NewRecordingRunner(t)
	r.Expect(gitIn(wt, "rev-parse", "--git-path", "info/exclude"), testutil.Reply{Stdout: missing + "\n"})
	if err := skills.RemoveLegacy(t.Context(), r, slog.Default(), wt); err != nil {
		t.Fatal(err)
	}
	r.Done()
	if exists(missing) {
		t.Errorf("%s was created", missing)
	}

	dir := legacySkill(t, wt, skills.CreateVerify, "x")
	r = testutil.NewRecordingRunner(t)
	r.Expect(gitIn(wt, "ls-files", "--", ".claude/skills/"+skills.CreateVerify), testutil.Reply{ExitCode: 128})
	if err := skills.RemoveLegacy(t.Context(), r, slog.Default(), wt); err == nil {
		t.Error("an unreadable git answer must be an error")
	}
	if !exists(dir) {
		t.Error("the skill was removed on an unreadable git answer")
	}
}
