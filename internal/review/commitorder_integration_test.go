//go:build integration

package review_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// orderRepo is a real git repository with a PR branch and a base that moves on, published as origin/main.
type orderRepo struct {
	t   *testing.T
	dir string
}

func newOrderRepo(t *testing.T) orderRepo {
	t.Helper()
	r := orderRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", baseBranch)
	r.commit("README.md")
	r.git("checkout", "-q", "-b", headBranch)
	r.publish()
	return r
}

// git runs git with a fixed author, date and config, apart from the host's.
func (r orderRepo) git(args ...string) string {
	r.t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv: append([]string{gitBin, "-C", r.dir}, args...),
		Env: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z"},
		Timeout: runtime.GitTimeout,
	})
	if err != nil {
		r.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(res.Stdout))
}

// commit adds one commit that writes files.
func (r orderRepo) commit(files ...string) {
	r.t.Helper()
	for _, f := range files {
		p := filepath.Join(r.dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f+"\n"), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git(append([]string{"add", "--"}, files...)...)
	r.git("commit", "-q", "-m", files[0])
}

// mergeBase commits files on the base branch and merges it into the PR branch.
func (r orderRepo) mergeBase(files ...string) {
	r.t.Helper()
	r.git("checkout", "-q", baseBranch)
	r.commit(files...)
	r.publish()
	r.git("checkout", "-q", headBranch)
	r.git("merge", "-q", "--no-ff", "--no-edit", baseBranch)
}

func (r orderRepo) publish() {
	r.t.Helper()
	r.git("update-ref", "refs/remotes/"+gitRemote+"/"+baseBranch, "refs/heads/"+baseBranch)
}

func (r orderRepo) head() string { return r.git("rev-parse", "--short=40", "HEAD") }

// gitRunner runs git for real; it fakes claude and the fetch, since the repository has no remote.
type gitRunner struct{ prompt *string }

func (g gitRunner) Run(ctx context.Context, c runtime.Cmd) (runtime.Result, error) {
	switch {
	case c.Argv[0] == claudeBin:
		*g.prompt = string(c.Stdin)
		return runtime.Result{Stdout: []byte(okJSON)}, nil
	case c.Argv[3] == gitFetch:
		return runtime.Result{}, nil
	}
	return exec.Runner{}.Run(ctx, c)
}

// prompt reviews the repository's HEAD and returns the claude prompt.
func (r orderRepo) prompt() string {
	r.t.Helper()
	var prompt string
	f := newForge(nil, []forge.Comment{comment(9, readyBody)})
	f.pr.HeadSHA = r.head()
	req := request()
	req.Dir, req.Head = r.dir, f.pr.HeadSHA
	if _, err := newSetup(gitRunner{&prompt}, f).reviewer().Review(context.Background(), req); err != nil {
		r.t.Fatalf("Review: %v", err)
	}
	return prompt
}

// TestReviewTestFirstOrderRealGitOC60 covers SCENARIOS OC-60: a merge from the base lists no files.
func TestReviewTestFirstOrderRealGitOC60(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Run("OC-60_a_docs_only_branch_with_a_base_merge_is_not_applicable", func(t *testing.T) {
		r := newOrderRepo(t)
		r.commit(specFile)
		docs := r.head()
		r.mergeBase(testFile, srcFile)
		wantIn(t, r.prompt(), "1. "+docs+": "+specFile+"\n2. "+r.head()+": \n", "Test-first order: not applicable")
	})
	t.Run("OC-60_a_test_file_of_a_base_merge_hides_no_wrong_order", func(t *testing.T) {
		r := newOrderRepo(t)
		r.mergeBase("internal/y/y_test.go")
		r.commit(srcFile)
		source := r.head()
		r.commit(testFile)
		wantIn(t, r.prompt(), wantBroken, "source first changes in "+source[:12])
	})
	t.Run("OC-60_test_then_base_merge_then_source_is_test_first", func(t *testing.T) {
		r := newOrderRepo(t)
		r.commit(testFile)
		test := r.head()
		r.mergeBase("internal/y/y.go", "internal/y/y_test.go")
		r.commit(srcFile)
		wantIn(t, r.prompt(), wantOK+" (tests first change in "+test[:12]+", source in "+r.head()[:12])
	})
}

func wantIn(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("prompt lacks %q:\n%s", w, got)
		}
	}
}
