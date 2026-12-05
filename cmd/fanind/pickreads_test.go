package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const readsDir = "/work/alpha"

type listForge struct {
	forge.Forge
	prs []forge.PR
	err error
}

func (f listForge) ListOpen(context.Context, string) ([]forge.PR, error) { return f.prs, f.err }

func readsFor(t *testing.T, kind forge.Kind, f forge.Forge) (pickReads, *testutil.RecordingRunner) {
	t.Helper()
	res, err := forge.NewResolver(map[string]forge.Named{"f": {Kind: kind, Client: f}}, map[string]string{project: "f"})
	if err != nil {
		t.Fatal(err)
	}
	r := testutil.NewRecordingRunner(t)
	r.Expect([]string{"git", "-C", readsDir, gitRemote, gitGetURL, gitOrigin}, testutil.Reply{Stdout: "git@github.com:o/r.git\n"})
	return pickReads{forges: &forges{res: res, runner: r}, runner: r}, r
}

var (
	lsRemote = []string{"git", "-C", readsDir, "ls-remote", "--heads", gitOrigin}
	issueArg = []string{"gh", "issue", "list", ghRepoFlag, "o/r", "--state", "open", "--label", "needs-owner", "--limit", "1000",
		ghJSONFlag, "title"}
)

// see SCENARIOS PK-10
func TestPickReadsTaken(t *testing.T) {
	t.Run("PK-10_GitHub_reads_PRs_branches_and_owner_issues", func(t *testing.T) {
		rd, r := readsFor(t, forge.KindGitHub, listForge{prs: []forge.PR{{HeadBranch: "feat/ap-2-x", Title: "feat: AP-2"}}})
		r.Expect(lsRemote, testutil.Reply{Stdout: "abc\trefs/heads/main\ndef\trefs/heads/fix/ap-3-y\n"})
		r.Expect(issueArg, testutil.Reply{Stdout: `[{"title":"Owner decision: AP-4"}]`})
		got, err := rd.Taken(context.Background(), pick.Request{Project: project, Forge: pick.ForgeGitHub, Dir: readsDir})
		if err != nil {
			t.Fatalf("Taken: %v", err)
		}
		want := pick.Taken{PRs: []string{"feat/ap-2-x", "feat: AP-2"}, Branches: []string{"main", "fix/ap-3-y"},
			OwnerIssues: []string{"Owner decision: AP-4"}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("taken (-want +got):\n%s", diff)
		}
		r.Done()
	})
	t.Run("PK-10_Gitea_reads_no_issues", func(t *testing.T) {
		rd, r := readsFor(t, forge.KindGitea, listForge{})
		r.Expect(lsRemote, testutil.Reply{Stdout: "abc\trefs/heads/main\n"})
		got, err := rd.Taken(context.Background(), pick.Request{Project: project, Forge: pick.ForgeGitea, Dir: readsDir})
		if err != nil || len(got.OwnerIssues) != 0 {
			t.Errorf("Taken = %+v, %v", got, err)
		}
		r.Done()
	})
	t.Run("PK-10_unreadable_answers_are_errors", func(t *testing.T) {
		boom := errors.New("down")
		rd, _ := readsFor(t, forge.KindGitHub, listForge{err: boom})
		if _, err := rd.Taken(context.Background(), pick.Request{Project: project, Dir: readsDir}); !errors.Is(err, boom) {
			t.Errorf("PR list err = %v, want the cause", err)
		}
		rd, r := readsFor(t, forge.KindGitHub, listForge{})
		r.Expect(lsRemote, testutil.Reply{Stderr: "no remote", ExitCode: 128})
		if _, err := rd.Taken(context.Background(), pick.Request{Project: project, Dir: readsDir}); err == nil {
			t.Error("ls-remote failure: want an error")
		}
		rd, r = readsFor(t, forge.KindGitHub, listForge{})
		r.Expect(lsRemote, testutil.Reply{})
		r.Expect(issueArg, testutil.Reply{Stdout: `not json`})
		if _, err := rd.Taken(context.Background(), pick.Request{Project: project, Forge: pick.ForgeGitHub, Dir: readsDir}); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("issue list err = %v, want ErrUnreadable", err)
		}
	})
}
