//go:build integration && linux

package sched

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

const stackShared = "shared.txt"

// stackRepo is an origin with a clone whose branch first changes stackShared against the base.
type stackRepo struct {
	t      *testing.T
	origin string
	clone  string
	p      config.Project
	g      GitBranchWork
	head   string
}

func (r *stackRepo) git(dir string, args ...string) string {
	r.t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{Timeout: runtime.GitTimeout,
		Argv: append([]string{gitBin, "-C", dir}, args...)})
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSpace(string(res.Stdout))
}

func (r *stackRepo) commit(file, text, subject string) string {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.clone, file), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git(r.clone, "add", "-A")
	r.git(r.clone, "commit", "-q", "-m", subject)
	return r.git(r.clone, "rev-parse", "HEAD")
}

// see SCENARIOS CH-117
func TestStackFilesGit(t *testing.T) {
	dir := t.TempDir()
	r := &stackRepo{t: t, origin: filepath.Join(dir, "origin.git"), clone: filepath.Join(dir, "clone"),
		g: GitBranchWork{Runner: exec.Runner{}}}
	r.p = config.Project{Name: projAlpha, Path: r.clone, Base: baseMain}
	r.git(dir, "init", "-q", "--bare", "-b", baseMain, r.origin)
	r.git(dir, "clone", "-q", r.origin, r.clone)
	r.git(r.clone, "config", "user.name", "t")
	r.git(r.clone, "config", "user.email", "t@t")
	r.git(r.clone, "checkout", "-q", "-B", baseMain)
	r.commit(stackShared, "1\n2\n", "chore: init")
	r.git(r.clone, "push", "-q", "origin", baseMain)
	r.git(r.clone, "checkout", "-q", "-b", "feat/1-first")
	r.head = r.commit(stackShared, "first\n2\n", "feat: first")
	t.Run("CH-117_the_files_of_the_predecessor_are_listed", func(t *testing.T) {
		got, err := r.g.StackFiles(t.Context(), r.p, r.clone, r.head)
		if diff := cmp.Diff([]string{stackShared}, got); err != nil || diff != "" {
			t.Errorf("StackFiles (err %v, -want +got):\n%s", err, diff)
		}
	})
	t.Run("CH-117_an_unknown_head_is_an_error", func(t *testing.T) {
		if _, err := r.g.StackFiles(t.Context(), r.p, r.clone, strings.Repeat("0", 40)); err == nil {
			t.Error("StackFiles = nil, want an error")
		}
	})
}
