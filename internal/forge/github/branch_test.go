package github_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	keyRollup = "statusCheckRollup"
	headOID   = "abc1234"
)

var _ forge.BranchChecks = (*github.Client)(nil)

// branchDoc is the GraphQL answer for the head of main with the given rollup nodes; nil nodes is no rollup.
func branchDoc(more bool, nodes ...any) map[string]any {
	target := map[string]any{"oid": headOID, keyRollup: nil}
	if nodes != nil {
		target[keyRollup] = map[string]any{"contexts": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": more}, "nodes": nodes}}
	}
	return map[string]any{"data": map[string]any{"repository": map[string]any{"ref": map[string]any{
		"target": target}}}}
}

func TestBranchChecks(t *testing.T) {
	argv := []string{"gh", api, "graphql", "-f", "query=" + github.BranchChecksQuery, "-f", "owner=acme",
		"-f", "name=widget", "-f", "ref=refs/heads/main"}
	t.Run("MG-8_reads_the_head_sha_and_the_check_runs_and_statuses_of_the_branch_head", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: marshal(t, branchDoc(false,
			checkRun("ci", completed, "FAILURE", "2026-11-25T09:00:00Z", doneAt),
			commitStatus("deploy", success, keyCreated, doneAt)))})
		got, err := c.BranchChecks(context.Background(), repo, baseBranch)
		at := time.Date(2026, 11, 25, 9, 5, 0, 0, time.UTC)
		want := forge.BranchHead{SHA: headOID, Checks: []forge.Check{
			{Name: "ci", CheckRun: true, State: forge.CheckFailure, UpdatedAt: at, StartedAt: at.Add(-5 * time.Minute)},
			{Name: "deploy", State: forge.CheckSuccess, UpdatedAt: at},
		}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("BranchChecks err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("GH-102_the_branch_head_check_carries_the_run_id_of_its_url", func(t *testing.T) {
		c, r := newClient(t)
		run := checkRun("ci", completed, success, doneAt, doneAt)
		run["detailsUrl"] = "https://github.com/acme/widget/actions/runs/123/job/456"
		r.Expect(argv, testutil.Reply{Stdout: marshal(t, branchDoc(false, run))})
		got, err := c.BranchChecks(context.Background(), repo, baseBranch)
		if err != nil || len(got.Checks) != 1 || got.Checks[0].RunID != 123 {
			t.Errorf("BranchChecks = %#v, %v; want one check of run 123", got, err)
		}
		if !strings.Contains(github.BranchChecksQuery, "detailsUrl") {
			t.Errorf("BranchChecksQuery does not ask for detailsUrl:\n%s", github.BranchChecksQuery)
		}
	})
	t.Run("UI-30_the_head_carries_its_commit_headline", func(t *testing.T) {
		c, r := newClient(t)
		doc := branchDoc(false)
		target := doc["data"].(map[string]any)["repository"].(map[string]any)["ref"].(map[string]any)["target"].(map[string]any)
		target["messageHeadline"] = "feat: x (#41)"
		r.Expect(argv, testutil.Reply{Stdout: marshal(t, doc)})
		got, err := c.BranchChecks(context.Background(), repo, baseBranch)
		if err != nil || got.Title != "feat: x (#41)" {
			t.Errorf("BranchChecks = %#v, %v; want the headline as Title", got, err)
		}
	})
	t.Run("MG-8_no_rollup_is_no_checks", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: marshal(t, branchDoc(false))})
		if got, err := c.BranchChecks(context.Background(), repo, baseBranch); err != nil || got.Checks == nil ||
			len(got.Checks) != 0 || got.SHA != headOID {
			t.Errorf("BranchChecks = %#v, %v; want the head without checks", got, err)
		}
	})
	t.Run("MG-8_missing_branch_is_not_found", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `{"data":{"repository":{"ref":null}}}`})
		if _, err := c.BranchChecks(context.Background(), repo, baseBranch); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	for name, out := range map[string]string{
		"MG-8_broken_json_is_unreadable":           `{"data":`,
		"MG-8_no_repository_is_unreadable":         `{"data":{}}`,
		"MG-8_unknown_check_is_unreadable":         marshal(t, branchDoc(false, map[string]any{keyType: "Other"})),
		"MG-8_more_than_a_page_is_unreadable":      marshal(t, branchDoc(true, checkRun("ci", completed, success, doneAt, doneAt))),
		"MG-8_a_head_without_an_oid_is_unreadable": `{"data":{"repository":{"ref":{"target":{"statusCheckRollup":null}}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, testutil.Reply{Stdout: out})
			if _, err := c.BranchChecks(context.Background(), repo, baseBranch); !errors.Is(err, forge.ErrUnreadable) {
				t.Errorf("err = %v, want ErrUnreadable", err)
			}
		})
	}
	t.Run("MG-8_network_failure", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if _, err := c.BranchChecks(context.Background(), repo, baseBranch); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrNetwork", err)
		}
	})
	t.Run("repo_without_owner_is_refused_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		if _, err := c.BranchChecks(context.Background(), "widget", baseBranch); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

var _ forge.CommitChecks = (*github.Client)(nil)

// commitDoc is the GraphQL answer for one commit with the given rollup nodes; nil nodes is no rollup.
func commitDoc(nodes ...any) map[string]any {
	object := map[string]any{keyRollup: nil}
	if nodes != nil {
		object[keyRollup] = map[string]any{"contexts": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": false}, "nodes": nodes}}
	}
	return map[string]any{"data": map[string]any{"repository": map[string]any{"object": object}}}
}

func TestCommitChecks(t *testing.T) {
	const sha = "abc123def4567890"
	argv := []string{"gh", api, "graphql", "-f", "query=" + github.CommitChecksQuery, "-f", "owner=acme",
		"-f", "name=widget", "-f", "oid=" + sha}
	t.Run("OC-3_reads_the_statuses_of_one_commit", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: marshal(t, commitDoc(commitStatus("fanin/review", success, keyCreated,
			doneAt)))})
		got, err := c.CommitChecks(context.Background(), repo, sha)
		want := []forge.Check{{Name: "fanin/review", State: forge.CheckSuccess,
			UpdatedAt: time.Date(2026, 11, 25, 9, 5, 0, 0, time.UTC)}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("CommitChecks err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("OC-3_no_rollup_is_no_checks", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: marshal(t, commitDoc())})
		if got, err := c.CommitChecks(context.Background(), repo, sha); err != nil || got == nil || len(got) != 0 {
			t.Errorf("CommitChecks = %#v, %v; want an empty list", got, err)
		}
	})
	t.Run("OC-3_missing_commit_is_not_found", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `{"data":{"repository":{"object":null}}}`})
		if _, err := c.CommitChecks(context.Background(), repo, sha); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	for name, out := range map[string]string{
		"OC-3_broken_json_is_unreadable":   `{"data":`,
		"OC-3_no_repository_is_unreadable": `{"data":{}}`,
		"OC-3_unknown_check_is_unreadable": marshal(t, commitDoc(map[string]any{keyType: "Other"})),
	} {
		t.Run(name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, testutil.Reply{Stdout: out})
			if _, err := c.CommitChecks(context.Background(), repo, sha); !errors.Is(err, forge.ErrUnreadable) {
				t.Errorf("err = %v, want ErrUnreadable", err)
			}
		})
	}
	t.Run("sha_that_is_no_hex_is_refused_before_gh", func(t *testing.T) {
		c, _ := newClient(t)
		if _, err := c.CommitChecks(context.Background(), repo, "-main"); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}
