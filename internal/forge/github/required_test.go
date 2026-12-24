package github_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var _ forge.RequiredChecks = (*github.Client)(nil)

var (
	rulesArgv      = []string{"gh", api, "repos/" + repo + "/rules/branches/main"}
	protectionArgv = []string{"gh", api, "repos/" + repo + "/branches/main/protection/required_status_checks"}
)

// see SCENARIOS GH-27
func TestRequiredChecks(t *testing.T) {
	notProtected := testutil.Reply{ExitCode: 1, Stderr: "gh: Branch not protected (HTTP 404)"}
	t.Run("GH-27_reads_the_ruleset_and_the_branch_protection_contexts", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Stdout: `[{"type":"deletion"},{"type":"required_status_checks","parameters":
			{"required_status_checks":[{"context":"ci"},{"context":"render"}]}}]`})
		r.Expect(protectionArgv, testutil.Reply{Stdout: `{"contexts":["ci","lint"],"checks":[{"context":"ci"},{"context":"lint"}]}`})
		got, err := c.RequiredChecks(context.Background(), repo, baseBranch)
		if diff := cmp.Diff([]string{"ci", "render", "lint"}, got); err != nil || diff != "" {
			t.Errorf("RequiredChecks = %v, %v (-want +got):\n%s", got, err, diff)
		}
	})
	t.Run("GH-27_an_unprotected_branch_requires_nothing", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Stdout: `[]`})
		r.Expect(protectionArgv, notProtected)
		got, err := c.RequiredChecks(context.Background(), repo, baseBranch)
		if err != nil || len(got) != 0 {
			t.Errorf("RequiredChecks = %v, %v, want none", got, err)
		}
	})
	t.Run("GH-27_an_unreadable_answer_is_an_error_not_no_requirements", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Stdout: `{"broken"`})
		if _, err := c.RequiredChecks(context.Background(), repo, baseBranch); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("GH-27_a_refused_read_is_an_error_not_no_requirements", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Stdout: `[]`})
		r.Expect(protectionArgv, testutil.Reply{ExitCode: 1, Stderr: "gh: Resource not accessible by integration (HTTP 403)"})
		if got, err := c.RequiredChecks(context.Background(), repo, baseBranch); err == nil {
			t.Errorf("RequiredChecks = %v, nil, want an error", got)
		}
	})
	t.Run("GH-27_a_merge_the_base_branch_policy_refuses_is_ErrMergePolicy", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: "X Pull request is not mergeable: the base branch policy prohibits the merge"})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		if err := c.SquashMerge(context.Background(), squash); !errors.Is(err, forge.ErrMergePolicy) {
			t.Errorf("err = %v, want ErrMergePolicy", err)
		}
	})
}

// see SCENARIOS GH-55
func TestRequiredChecksInterrupted(t *testing.T) {
	t.Run("GH-55_a_read_cancelled_by_shutdown_is_the_contexts_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{Hang: true})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { _, err := c.RequiredChecks(ctx, repo, baseBranch); done <- err }()
		<-r.Hung()
		cancel()
		err := <-done
		if !errors.Is(err, context.Canceled) || errors.Is(err, forge.ErrAuth) || strings.Contains(err.Error(), "gh auth") {
			t.Errorf("err = %v, want context.Canceled without an auth hint", err)
		}
	})
	t.Run("GH-55_a_signal_killed_gh_is_transient_without_an_auth_hint", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{ExitCode: -1})
		_, err := c.RequiredChecks(context.Background(), repo, baseBranch)
		if !forge.Transient(err) || strings.Contains(err.Error(), "gh auth") {
			t.Errorf("err = %v, want a transient error without an auth hint", err)
		}
	})
	t.Run("GH-55_an_unclassified_failure_has_no_auth_hint", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{ExitCode: 1, Stderr: "gh: something odd"})
		_, err := c.RequiredChecks(context.Background(), repo, baseBranch)
		if err == nil || strings.Contains(err.Error(), "gh auth") {
			t.Errorf("err = %v, want an error without an auth hint", err)
		}
	})
	t.Run("GH-55_an_auth_failure_keeps_the_auth_hint", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(rulesArgv, testutil.Reply{ExitCode: 1, Stderr: "gh: Bad credentials (HTTP 401)"})
		_, err := c.RequiredChecks(context.Background(), repo, baseBranch)
		if !errors.Is(err, forge.ErrAuth) || !strings.Contains(err.Error(), "gh auth status") {
			t.Errorf("err = %v, want ErrAuth with the auth hint", err)
		}
	})
}

// see SCENARIOS RH-24
func TestBranchProtectedRH24(t *testing.T) {
	argv := []string{"gh", api, "repos/" + repo + "/branches/feat/a%23b"}
	for _, tc := range []struct {
		name    string
		reply   testutil.Reply
		want    bool
		wantErr bool
	}{
		{"protected", testutil.Reply{Stdout: `{"name":"x","protected":true}`}, true, false},
		{"not protected", testutil.Reply{Stdout: `{"name":"x","protected":false}`}, false, false},
		{"not on the forge yet", testutil.Reply{ExitCode: 1, Stderr: "gh: Branch not found (HTTP 404)"}, false, false},
		{"refused", testutil.Reply{ExitCode: 1, Stderr: "gh: Resource not accessible (HTTP 403)"}, false, true},
		{"unreadable", testutil.Reply{Stdout: `{"broken"`}, false, true},
		{"no protected field", testutil.Reply{Stdout: `{}`}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, tc.reply)
			got, err := c.BranchProtected(context.Background(), repo, "feat/a#b")
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("BranchProtected = %v, %v", got, err)
			}
		})
	}
	c, _ := newClient(t)
	if _, err := c.BranchProtected(context.Background(), "bad", "x"); !errors.Is(err, forge.ErrInvalidRequest) {
		t.Errorf("bad repo = %v, want ErrInvalidRequest", err)
	}
}
