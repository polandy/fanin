//go:build integration

package formal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
)

type execRunner struct{}

func (execRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	c := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	c.Dir = cmd.Dir
	out, err := c.Output()
	if ee, ok := err.(*exec.ExitError); ok {
		return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: ee.ExitCode()}
	}
	return runtime.Result{Stdout: out}, err
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir, file string) string {
	t.Helper()
	p := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(git(t, dir, "rev-list", "--all", "--count")+file+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-m", "c "+file)
	return git(t, dir, "rev-parse", "HEAD")
}

// TestStalenessRealGitFV6 (see SCENARIOS FV-6): the same verdicts against a real repository.
func TestStalenessRealGitFV6(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	sync := commit(t, dir, "internal/gate/gate.go")
	other := commit(t, dir, "README.md")
	covered := commit(t, dir, "internal/gate/gate.go")
	rec := Record{Property: "p", Files: []string{"internal/gate/**"}, SyncCommit: sync, Repo: dir}
	ctx := context.Background()

	got, err := Staleness(ctx, execRunner{}, rec, other)
	if err != nil || got.Stale {
		t.Fatalf("only README changed: %+v, %v; want fresh", got, err)
	}
	got, err = Staleness(ctx, execRunner{}, rec, covered)
	if err != nil || !got.Stale || !cmp.Equal(got.Files, []string{"internal/gate/gate.go"}) {
		t.Fatalf("covered file changed: %+v, %v; want stale", got, err)
	}
	rec.SyncCommit = "deadbeefdeadbeef"
	got, err = Staleness(ctx, execRunner{}, rec, covered)
	if err != nil || !got.Stale || got.Reason == "" {
		t.Fatalf("unknown sync commit: %+v, %v; want stale with reason", got, err)
	}
	rec.Repo = t.TempDir()
	if _, err := Staleness(ctx, execRunner{}, rec, covered); err == nil {
		t.Fatal("not a repository: want an error")
	}
}
