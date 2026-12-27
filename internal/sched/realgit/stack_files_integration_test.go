//go:build integration

package realgit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
)

const stackShared = "shared.txt"

// see SCENARIOS CH-118
func TestStackFilesGit(t *testing.T) {
	dir := t.TempDir()
	origin, clone := filepath.Join(dir, "origin.git"), filepath.Join(dir, "clone")
	git := func(d string, args ...string) string {
		t.Helper()
		res, err := exec.Runner{}.Run(t.Context(), runtime.Cmd{Timeout: runtime.GitTimeout,
			Argv: append([]string{"git", "-C", d, "-c", "user.name=t", "-c", "user.email=t@example.com",
				"-c", "commit.gpgsign=false"}, args...)})
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(res.Stdout))
	}
	commit := func(file, text, subject string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(clone, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(clone, "add", "-A")
		git(clone, "commit", "-q", "-m", subject)
		return git(clone, "rev-parse", "HEAD")
	}
	g := sched.GitBranchWork{Runner: exec.Runner{}}
	p := config.Project{Name: "alpha", Path: clone, Base: "main"}
	git(dir, "init", "-q", "--bare", "-b", "main", origin)
	git(dir, "clone", "-q", origin, clone)
	git(clone, "checkout", "-q", "-B", "main")
	commit(stackShared, "1\n2\n", "chore: init")
	git(clone, "push", "-q", "origin", "main")
	git(clone, "checkout", "-q", "-b", "feat/1-first")
	head := commit(stackShared, "first\n2\n", "feat: first")
	t.Run("CH-118_the_files_of_the_predecessor_are_listed", func(t *testing.T) {
		got, err := g.StackFiles(t.Context(), p, clone, head)
		if diff := cmp.Diff([]string{stackShared}, got); err != nil || diff != "" {
			t.Errorf("StackFiles (err %v, -want +got):\n%s", err, diff)
		}
	})
	t.Run("CH-118_an_unknown_head_is_an_error", func(t *testing.T) {
		if _, err := g.StackFiles(t.Context(), p, clone, strings.Repeat("0", 40)); err == nil {
			t.Error("StackFiles = nil, want an error")
		}
	})
}
