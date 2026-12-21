//go:build integration && linux

package scenariocheck_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/scenariocheck"
	"github.com/polandy/fanin/internal/scope"
)

const (
	openList    = "scripts/scenario-open.txt"
	baseline    = "quality/baseline.json"
	scenarioDoc = "docs/scenarios.md"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv: append([]string{"git", "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false",
			"-C", dir}, args...),
		Timeout: runtime.GitTimeout})
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(res.Stdout)
}

func put(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tighten adds a test for id on branch, drops its open line and lowers the baseline as a worker does.
func tighten(t *testing.T, repo, branch, id, open, count string) {
	t.Helper()
	gitIn(t, repo, "checkout", "-q", "-b", branch, "main")
	put(t, repo, "internal/"+branch+"/x_test.go", "package x\n\n// see SCENARIOS "+id+"\n")
	put(t, repo, openList, open)
	put(t, repo, baseline, "{\n  \"scenario_open\": "+count+"\n}\n")
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", branch)
}

// see SCENARIOS SC-36: two branches that each tighten both shared files merge, after the recompute, into a branch
// whose diff against the new main is still a tightening and whose open list passes the check.
func TestTwoTighteningsMergeSC36(t *testing.T) {
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	put(t, repo, ".gitattributes", openList+" merge=union\n")
	put(t, repo, scenarioDoc, "# S\n\n## 1. A\n\n**AA-1**\n- x\n\n**AA-2**\n- x\n\n**AA-3**\n- x\n")
	put(t, repo, openList, "AA-1\tx\nAA-2\tx\nAA-3\tx\n")
	put(t, repo, baseline, "{\n  \"scenario_open\": 3\n}\n")
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "base")
	tighten(t, repo, "a", "AA-1", "AA-2\tx\nAA-3\tx\n", "2")
	tighten(t, repo, "b", "AA-2", "AA-1\tx\nAA-3\tx\n", "2")

	gitIn(t, repo, "checkout", "-q", "main")
	gitIn(t, repo, "merge", "-q", "--ff-only", "a")
	gitIn(t, repo, "checkout", "-q", "b")
	gitIn(t, repo, "merge", "-q", "--no-edit", "main")

	opts := scenariocheck.Options{Scenarios: filepath.Join(repo, scenarioDoc), Dirs: []string{filepath.Join(repo, "internal")},
		Open: filepath.Join(repo, openList)}
	if _, err := scenariocheck.Prune(opts, filepath.Join(repo, baseline)); err != nil {
		t.Fatalf("Prune = %v", err)
	}
	gitIn(t, repo, "commit", "-q", "-am", "recompute")

	if _, err := scenariocheck.Check(opts); err != nil {
		t.Errorf("Check after the recompute = %v, want a clean open list", err)
	}
	patches, err := forge.SplitDiff(gitIn(t, repo, "diff", "--no-renames", "-U0", "main...HEAD", "--", openList, baseline))
	if err != nil {
		t.Fatal(err)
	}
	shared := []string{openList, baseline}
	if rest := scope.DropTightened(shared, shared, patches); len(rest) != 0 {
		t.Errorf("after the recompute %v loosen against main; patches %+v", rest, patches)
	}
	if got, want := read(t, filepath.Join(repo, openList)), "AA-3\tx\n"; got != want {
		t.Errorf("open list = %q, want %q", got, want)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
