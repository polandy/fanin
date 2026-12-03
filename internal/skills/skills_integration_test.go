//go:build integration && linux

package skills_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/skills"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv: append([]string{"git", "-c", "user.name=t", "-c", "user.email=t@t"}, args...), Dir: dir, Timeout: runtime.GitTimeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(res.Stdout)
}

// see SCENARIOS VF-19: in a real linked worktree the provisioned skill never shows in git status.
func TestVF19ProvisionedSkillNeverInGitStatus(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "main")
	if err := os.Mkdir(main, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, main, "init", "-q")
	git(t, main, "commit", "-q", "--allow-empty", "-m", "i")
	wt := filepath.Join(root, "wt")
	git(t, main, "worktree", "add", "-q", "-b", "feat/x", wt)
	if err := skills.Provision(context.Background(), exec.Runner{}, wt, skills.CreateVerification); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(wt, ".claude/skills/create-verification-skill/SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if got := git(t, wt, "status", "--porcelain", "--untracked-files=all"); got != "" {
		t.Errorf("git status = %q, want clean", got)
	}
}
