package github_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var scopesArgv = []string{"gh", "api", "-i", "user"}

func TestTokenScopes(t *testing.T) {
	t.Run("GH-54_the_scopes_header_lists_the_token_scopes", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(scopesArgv, testutil.Reply{Stdout: "HTTP/2.0 200 OK\r\nX-Oauth-Scopes: repo, read:org, workflow\r\n\r\n{\"login\":\"bot\"}"})
		got, err := c.TokenScopes(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"repo", "read:org", "workflow"}; !got.Known || !slices.Equal(got.Scopes, want) {
			t.Errorf("scopes = %+v, want known %v", got, want)
		}
		if got.Lacks(forge.ScopeWorkflow) {
			t.Error("a token with workflow lacks it")
		}
	})
	t.Run("GH-54_a_token_without_the_header_has_unknown_scopes_and_lacks_nothing", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(scopesArgv, testutil.Reply{Stdout: "HTTP/2.0 200 OK\r\nContent-Type: application/json\r\n\r\n{}"})
		got, err := c.TokenScopes(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got.Known || got.Lacks(forge.ScopeWorkflow) {
			t.Errorf("scopes = %+v, want unknown and lacking nothing", got)
		}
	})
	t.Run("GH-54_a_classic_token_with_repo_only_lacks_workflow", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(scopesArgv, testutil.Reply{Stdout: "HTTP/2.0 200 OK\r\nx-oauth-scopes: repo\r\n\r\n{}"})
		got, err := c.TokenScopes(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !got.Lacks(forge.ScopeWorkflow) {
			t.Errorf("scopes = %+v, want workflow missing", got)
		}
	})
	t.Run("GH-54_an_unreadable_scope_call_is_an_error_not_a_verdict", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(scopesArgv, testutil.Reply{ExitCode: 1, Stderr: "HTTP 401: Bad credentials (scopes)"})
		if _, err := c.TokenScopes(context.Background()); !errors.Is(err, forge.ErrAuth) {
			t.Errorf("err = %v, want ErrAuth", err)
		}
	})
}

func TestMergeMissingScope(t *testing.T) {
	t.Run("MG-27_a_merge_refused_for_the_workflow_scope_is_ErrTokenScope", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(mergeArgv, testutil.Reply{ExitCode: 1, Stderr: "GraphQL: refusing to allow an OAuth App to create or update workflow " +
			"`.github/workflows/ci.yml` without `workflow` scope (mergePullRequest)"})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		err := c.SquashMerge(context.Background(), squash)
		if !errors.Is(err, forge.ErrTokenScope) {
			t.Fatalf("err = %v, want ErrTokenScope", err)
		}
		if errors.Is(err, forge.ErrAuth) || errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want only a scope error", err)
		}
	})
}
