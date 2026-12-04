package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var _ forge.RequiredChecks = (*github.Client)(nil)

var (
	rulesArgv      = []string{"gh", "api", "repos/" + repo + "/rules/branches/main"}
	protectionArgv = []string{"gh", "api", "repos/" + repo + "/branches/main/protection/required_status_checks"}
)

// see SCENARIOS GH-25
func TestRequiredChecks(t *testing.T) {
	notProtected := testutil.Reply{ExitCode: 1, Stderr: "gh: Branch not protected (HTTP 404)"}
	t.Run("GH-25_reads_the_ruleset_and_the_branch_protection_contexts", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Stdout: `[{"type":"deletion"},{"type":"required_status_checks","parameters":
			{"required_status_checks":[{"context":"ci"},{"context":"render"}]}}]`})
		r.Expect(protectionArgv, testutil.Reply{Stdout: `{"contexts":["ci","lint"],"checks":[{"context":"ci"},{"context":"lint"}]}`})
		got, err := c.RequiredChecks(context.Background(), repo, baseBranch)
		if diff := cmp.Diff([]string{"ci", "render", "lint"}, got); err != nil || diff != "" {
			t.Errorf("RequiredChecks = %v, %v (-want +got):\n%s", got, err, diff)
		}
	})
	t.Run("GH-25_an_unprotected_branch_requires_nothing", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Stdout: `[]`})
		r.Expect(protectionArgv, notProtected)
		got, err := c.RequiredChecks(context.Background(), repo, baseBranch)
		if err != nil || len(got) != 0 {
			t.Errorf("RequiredChecks = %v, %v, want none", got, err)
		}
	})
	t.Run("GH-25_an_unreadable_answer_is_an_error_not_no_requirements", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Stdout: `{"broken"`})
		if _, err := c.RequiredChecks(context.Background(), repo, baseBranch); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("GH-25_a_refused_read_is_an_error_not_no_requirements", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Stdout: `[]`})
		r.Expect(protectionArgv, testutil.Reply{ExitCode: 1, Stderr: "gh: Resource not accessible by integration (HTTP 403)"})
		if got, err := c.RequiredChecks(context.Background(), repo, baseBranch); err == nil {
			t.Errorf("RequiredChecks = %v, nil, want an error", got)
		}
	})
	t.Run("GH-25_a_merge_the_base_branch_policy_refuses_is_ErrMergePolicy", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: "X Pull request is not mergeable: the base branch policy prohibits the merge"})
		if err := c.SquashMerge(context.Background(), squash); !errors.Is(err, forge.ErrMergePolicy) {
			t.Errorf("err = %v, want ErrMergePolicy", err)
		}
	})
}
