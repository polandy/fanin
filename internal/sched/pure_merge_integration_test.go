//go:build integration

package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// see SCENARIOS MG-43
func TestPureMergeOnRealGit(t *testing.T) {
	dir := t.TempDir()
	git := func(ctx context.Context, args ...string) (string, error) {
		res, err := exec.Runner{}.Run(ctx, runtime.Cmd{Argv: append([]string{"git", "-C", dir, "-c", "user.name=t", "-c",
			"user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...), Timeout: runtime.GitTimeout})
		return string(res.Stdout), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := git(t.Context(), args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(out)
	}
	commit := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		must("add", file)
		must("commit", "-q", "-m", "change "+file)
	}
	must("init", "-q", "-b", "main")
	commit("a.txt", "one\n")
	must("checkout", "-q", "-b", "feat")
	commit("feat.txt", "feat\n")
	must("checkout", "-q", "main")
	commit("main.txt", "main\n")
	must("checkout", "-q", "feat")
	must("merge", "-q", "--no-edit", "main")
	pure := must("rev-parse", "HEAD")
	commit("feat.txt", "edited by hand\n")
	edited := must("commit-tree", "HEAD^{tree}", "-p", pure+"^1", "-p", pure+"^2", "-m", "merge with an edit")

	for _, tc := range []struct {
		name, commit string
		want         error
	}{{"the_merge_git_made_is_pure", pure, nil}, {"a_merge_with_a_hand_edit_is_not", edited, errNotPure}} {
		t.Run("MG-43_"+tc.name, func(t *testing.T) {
			ids, err := commitParents(t.Context(), git, tc.commit)
			if err != nil || len(ids) != mergeParents {
				t.Fatalf("Parents = %v, %v; want two", ids, err)
			}
			if err := pureMerge(t.Context(), git, tc.commit, ids[0], ids[1], "main"); !errors.Is(err, tc.want) {
				t.Errorf("Pure = %v, want %v", err, tc.want)
			}
		})
	}
}
