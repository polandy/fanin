package github_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var _ forge.PushedRefs = (*github.Client)(nil)

const (
	fullSHA  = "abc123def4567890abc123def4567890abc123de"
	fullTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	fullRef  = "fanin/full"
	lintJob  = "lint"
	repoName = "widget"
	keyName  = "name"
	keyLogin = "login"

	repoOwner   = "acme"
	keyMore     = "hasNextPage"
	keyContexts = "contexts"
	graphQL     = "graphql"
	unknownType = "Other"
	cutShort    = `{"data":`
	noRepo      = `{"data":{}}`
)

// onRef names the branch the check run's suite ran for.
func onRef(run map[string]any, ref string) map[string]any {
	run["checkSuite"] = map[string]any{"branch": map[string]any{keyName: ref},
		"workflowRun": map[string]any{"workflow": map[string]any{keyName: "ci"}}}
	return run
}

// refPage is one page of the checks of commit sha; a non-empty next is the cursor of another page.
func refPage(sha string, total int, next string, nodes ...any) map[string]any {
	contexts := map[string]any{"totalCount": total}
	contexts["nodes"], contexts["pageInfo"] = nodes, map[string]any{keyMore: next != "", "endCursor": next}
	object := map[string]any{"oid": sha, keyRollup: map[string]any{keyContexts: contexts}}
	doc := commitDoc()
	doc["data"].(map[string]any)["repository"].(map[string]any)["object"] = object
	return doc
}

func refArgv(after string) []string {
	argv := []string{"gh", api, graphQL, "-f", "query=" + github.RefChecksQuery, "-f", "owner=" + repoOwner,
		"-f", "name=" + repoName, "-f", "oid=" + fullSHA}
	if after != "" {
		argv = append(argv, "-f", "after="+after)
	}
	return argv
}

// see SCENARIOS MG-59
func TestRefChecks(t *testing.T) {
	at := time.Date(2026, 11, 25, 9, 5, 0, 0, time.UTC)
	red := onRef(checkRun(lintJob, completed, "FAILURE", doneAt, doneAt), headBranch)
	skipped := onRef(checkRun(lintJob, completed, "SKIPPED", "2026-11-25T09:30:00Z", "2026-11-25T09:30:00Z"), fullRef)
	t.Run("MG-59_every_page_is_read_and_each_check_names_the_ref_it_ran_for", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(refArgv(""), testutil.Reply{Stdout: marshal(t, refPage(fullSHA, 4, "c2", red,
			onRef(checkRun("full set", "IN_PROGRESS", "", doneAt, ""), fullRef)))})
		r.Expect(refArgv("c2"), testutil.Reply{Stdout: marshal(t, refPage(fullSHA, 4, "", skipped,
			commitStatus(reviewContext, success, keyCreated, doneAt)))})
		got, err := c.RefChecks(t.Context(), repo, fullSHA)
		late := at.Add(25 * time.Minute)
		want := []forge.RefCheck{
			{Ref: headBranch, Check: forge.Check{Name: lintJob, CheckRun: true, Workflow: "ci", State: forge.CheckFailure, UpdatedAt: at, StartedAt: at}},
			{Ref: fullRef, Check: forge.Check{Name: "full set", CheckRun: true, Workflow: "ci", State: forge.CheckPending, UpdatedAt: at, StartedAt: at}},
			{Ref: fullRef, Check: forge.Check{Name: lintJob, CheckRun: true, Workflow: "ci", State: forge.CheckSkipped, UpdatedAt: late, StartedAt: late}},
			{Check: forge.Check{Name: reviewContext, State: forge.CheckSuccess, UpdatedAt: at}},
		}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("RefChecks err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("MG-59_a_run_without_a_branch_has_no_ref", func(t *testing.T) {
		c, r := newClient(t)
		run := checkRun(lintJob, completed, success, doneAt, doneAt)
		run["checkSuite"] = map[string]any{"branch": nil}
		r.Expect(refArgv(""), testutil.Reply{Stdout: marshal(t, refPage(fullSHA, 1, "", run))})
		if got, err := c.RefChecks(t.Context(), repo, fullSHA); err != nil || len(got) != 1 || got[0].Ref != "" {
			t.Errorf("RefChecks = %+v, %v; want one check without a ref", got, err)
		}
	})
	t.Run("MG-59_no_rollup_is_no_checks", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(refArgv(""), testutil.Reply{Stdout: `{"data":{"repository":{"object":{"oid":"` + fullSHA +
			`","statusCheckRollup":null}}}}`})
		if got, err := c.RefChecks(t.Context(), repo, fullSHA); err != nil || got == nil || len(got) != 0 {
			t.Errorf("RefChecks = %#v, %v; want an empty list", got, err)
		}
	})
	for name, tc := range map[string]struct {
		reply testutil.Reply
		want  error
	}{
		"broken_json":       {testutil.Reply{Stdout: cutShort}, forge.ErrUnreadable},
		"no_repository":     {testutil.Reply{Stdout: noRepo}, forge.ErrUnreadable},
		"another_commit":    {testutil.Reply{Stdout: marshal(t, refPage(fullTree, 1, "", red))}, forge.ErrUnreadable},
		"an_unknown_check":  {testutil.Reply{Stdout: marshal(t, refPage(fullSHA, 1, "", map[string]any{keyType: unknownType}))}, forge.ErrUnreadable},
		"a_list_cut_short":  {testutil.Reply{Stdout: marshal(t, refPage(fullSHA, 2, "", red))}, forge.ErrUnreadable},
		"an_unknown_commit": {testutil.Reply{Stdout: `{"data":{"repository":{"object":null}}}`}, forge.ErrNotFound},
		"a_network_failure": {testutil.Reply{ExitCode: 1, Stderr: netStderr}, forge.ErrNetwork},
	} {
		t.Run("MG-59_"+name+"_gives_no_checks", func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(refArgv(""), tc.reply)
			if got, err := c.RefChecks(t.Context(), repo, fullSHA); !errors.Is(err, tc.want) || got != nil {
				t.Errorf("RefChecks = %+v, %v; want %v", got, err, tc.want)
			}
		})
	}
	t.Run("MG-59_a_page_without_a_cursor_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(refArgv(""), testutil.Reply{Stdout: strings.Replace(marshal(t, refPage(fullSHA, 2, "c2", red)), `"c2"`, `""`, 1)})
		if got, err := c.RefChecks(t.Context(), repo, fullSHA); !errors.Is(err, forge.ErrUnreadable) || got != nil {
			t.Errorf("RefChecks = %+v, %v; want ErrUnreadable", got, err)
		}
	})
	t.Run("MG-59_more_pages_than_the_limit_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		after := ""
		for range github.RefChecksMaxPages {
			r.Expect(refArgv(after), testutil.Reply{Stdout: marshal(t, refPage(fullSHA, 9999, "next", red))})
			after = "next"
		}
		if got, err := c.RefChecks(t.Context(), repo, fullSHA); !errors.Is(err, forge.ErrUnreadable) || got != nil {
			t.Errorf("RefChecks = %+v, %v; want ErrUnreadable", got, err)
		}
	})
	for _, bad := range [][2]string{{repoName, fullSHA}, {repo, "abc1234"}, {repo, baseBranch}} {
		t.Run("MG-59_"+bad[0]+"_at_"+bad[1]+"_is_refused_before_gh", func(t *testing.T) {
			c, _ := newClient(t)
			if _, err := c.RefChecks(t.Context(), bad[0], bad[1]); !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("RefChecks = %v, want ErrInvalidRequest", err)
			}
			if _, err := c.CommitTree(t.Context(), bad[0], bad[1]); !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("CommitTree = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

// see SCENARIOS MG-59
func TestCommitTree(t *testing.T) {
	argv := []string{"gh", api, "repos/acme/widget/git/commits/" + fullSHA}
	for name, tc := range map[string]struct {
		reply testutil.Reply
		tree  string
		want  error
	}{
		"the_commit's_tree": {testutil.Reply{Stdout: `{"sha":"` + fullSHA + `","tree":{"sha":"` + fullTree + `"}}`}, fullTree, nil},
		"another_commit":    {testutil.Reply{Stdout: `{"sha":"` + fullTree + `","tree":{"sha":"` + fullTree + `"}}`}, "", forge.ErrUnreadable},
		"no_tree":           {testutil.Reply{Stdout: `{"sha":"` + fullSHA + `"}`}, "", forge.ErrUnreadable},
		"broken_json":       {testutil.Reply{Stdout: `{`}, "", forge.ErrUnreadable},
		"an_unknown_commit": {testutil.Reply{ExitCode: 1, Stderr: notFound}, "", forge.ErrNotFound},
	} {
		t.Run("MG-59_"+name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, tc.reply)
			if got, err := c.CommitTree(t.Context(), repo, fullSHA); got != tc.tree || !errors.Is(err, tc.want) {
				t.Errorf("CommitTree = %q, %v; want %q, %v", got, err, tc.tree, tc.want)
			}
		})
	}
}
