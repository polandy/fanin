package main

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/gitea"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
)

const refsCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// refsForge is a forge with CI on pushed refs; it records what it was asked for.
type refsForge struct {
	forge.Forge
	asked []string
}

func (f *refsForge) PR(_ context.Context, repo string, n int) (forge.PR, error) {
	f.asked = append(f.asked, repo)
	return forge.PR{Repo: repo, Number: n}, nil
}

func (f *refsForge) RefChecks(_ context.Context, repo, sha string) ([]forge.RefCheck, error) {
	f.asked = append(f.asked, repo+"@"+sha)
	return []forge.RefCheck{{Ref: string(forge.RefFull)}}, nil
}

func (f *refsForge) CommitTree(_ context.Context, repo, sha string) (string, error) {
	f.asked = append(f.asked, repo+"@"+sha)
	return "tree", nil
}

// see SCENARIOS MG-51
func TestSchedWiresThePushPRs(t *testing.T) {
	sd, _, _, _ := mergeDeps(t)
	bw, ok := sd.Branches.(sched.GitBranchWork)
	if !ok || bw.Own == nil || bw.Own.PRs == nil {
		t.Errorf("MG-51: Branches = %+v, want an own repo that reads the PRs of a push", sd.Branches)
	}
}

// see SCENARIOS MG-51, MG-53
func TestForgesPushedRefs(t *testing.T) {
	t.Run("MG-51_the_pr_of_a_push_is_read_from_the_project's_repo", func(t *testing.T) {
		f := &refsForge{}
		fs, p := assetRig(t, f, 1)
		pr, err := fs.PushPR(t.Context(), p, originURL, 7)
		if err != nil || pr.Number != 7 || pr.Repo != prRepo {
			t.Errorf("PushPR = %+v, %v; want PR 7 of %s", pr, err, prRepo)
		}
	})
	for _, remote := range []string{"git@github.com:worker/r.git", "nowhere", "https://other.example/" + prRepo + ".git",
		"git@other.example:" + prRepo + ".git", "/srv/dir/" + prRepo, "file:///srv/dir/" + prRepo,
		"ssh://other.example%2F" + "@github.com/" + prRepo, "[other.example]" + "@github.com:" + prRepo} {
		t.Run("MG-51_a_push_to_"+remote+"_is_refused", func(t *testing.T) {
			f := &refsForge{}
			fs, p := assetRig(t, f, 1)
			if _, err := fs.PushPR(t.Context(), p, remote, 7); !errors.Is(err, forge.ErrInvalidRequest) || len(f.asked) != 0 {
				t.Errorf("PushPR = %v after asking %q, want %v before the forge", err, f.asked, forge.ErrInvalidRequest)
			}
		})
	}
	t.Run("MG-51_an_origin_that_named_another_repo_pushes_nothing", func(t *testing.T) {
		f := &refsForge{}
		fs, p := assetRig(t, f, 0)
		r := testutil.NewRecordingRunner(t)
		fs.runner = r
		origin := []string{gitBin, "-C", readsDir, gitRemote, gitGetURL, gitOrigin}
		r.Expect(origin, testutil.Reply{Stdout: "git@github.com:worker/r.git\n"})
		r.Expect(origin, testutil.Reply{Stdout: originURL})
		if _, err := fs.repo(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if _, err := fs.PushPR(t.Context(), p, originURL, 7); !errors.Is(err, errOriginMoved) || len(f.asked) != 0 {
			t.Errorf("PushPR = %v after asking %q, want %v before the forge", err, f.asked, errOriginMoved)
		}
		r.Done()
	})
	t.Run("MG-53_checks_and_tree_are_read_from_the_project's_repo", func(t *testing.T) {
		f := &refsForge{}
		fs, p := assetRig(t, f, 2)
		if got, err := fs.RefChecks(t.Context(), p, refsCommit); err != nil || len(got) != 1 {
			t.Errorf("RefChecks = %v, %v; want one check", got, err)
		}
		if got, err := fs.CommitTree(t.Context(), p, refsCommit); err != nil || got != "tree" {
			t.Errorf("CommitTree = %q, %v; want the tree", got, err)
		}
		for _, asked := range f.asked {
			if asked != prRepo+"@"+refsCommit {
				t.Errorf("asked for %s, want %s@%s", asked, prRepo, refsCommit)
			}
		}
	})
	t.Run("MG-53_a_forge_without_pushed_refs_supports_none_of_it", func(t *testing.T) {
		fs, p := assetRig(t, &requiredForge{}, 0)
		_, push := fs.PushPR(t.Context(), p, originURL, 7)
		_, checks := fs.RefChecks(t.Context(), p, refsCommit)
		_, tree := fs.CommitTree(t.Context(), p, refsCommit)
		for name, err := range map[string]error{"PushPR": push, "RefChecks": checks, "CommitTree": tree} {
			if !errors.Is(err, forge.ErrNoPushedRefs) {
				t.Errorf("%s = %v, want %v", name, err, forge.ErrNoPushedRefs)
			}
		}
	})
	t.Run("MG-53_only_the_github_client_has_pushed_refs", func(t *testing.T) {
		if _, ok := any((*gitea.Client)(nil)).(forge.PushedRefs); ok {
			t.Error("the Gitea client offers pushed refs, want none until its CI on them is proven (ADR-0039)")
		}
		if _, ok := any((*github.Client)(nil)).(forge.PushedRefs); !ok {
			t.Error("the GitHub client offers no pushed refs")
		}
	})
	t.Run("MG-53_an_unknown_project_is_an_error", func(t *testing.T) {
		fs, p := assetRig(t, &refsForge{}, 0)
		p.Name = "nobody"
		if _, err := fs.RefChecks(t.Context(), p, refsCommit); !errors.Is(err, forge.ErrUnknownProject) {
			t.Errorf("RefChecks = %v, want %v", err, forge.ErrUnknownProject)
		}
	})
	t.Run("MG-53_an_unreadable_origin_is_an_error", func(t *testing.T) {
		fs, p := assetRig(t, &refsForge{}, 0)
		r := testutil.NewRecordingRunner(t)
		fs.runner = r
		r.Expect([]string{gitBin, "-C", readsDir, gitRemote, gitGetURL, gitOrigin}, testutil.Reply{ExitCode: 2, Stderr: "no such remote"})
		if _, err := fs.CommitTree(t.Context(), p, refsCommit); err == nil {
			t.Error("CommitTree = nil, want the unreadable origin")
		}
		r.Done()
	})
}
