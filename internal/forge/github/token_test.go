package github_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

func TestToken(t *testing.T) {
	listArgv := []string{"gh", "pr", verbList, flagRepo, repo, "--state", "open", flagLimit, "1000", flagJSON,
		"number,title,url,state,headRefName,headRefOid,baseRefName,isCrossRepository"}
	for _, tc := range []struct {
		name        string
		opts        []github.Option
		wantEnv     []string
		wantSecrets []string
	}{
		{name: "SP-24_a_gh_call_receives_GH_TOKEN", opts: []github.Option{github.WithToken(forge.NewSecret(token))},
			wantEnv: []string{github.TokenVar + "=" + token}, wantSecrets: []string{github.TokenVar}},
		{name: "SP-24_without_a_token_gh_uses_its_own_login"},
		{name: "SP-24_an_empty_token_adds_nothing", opts: []github.Option{github.WithToken(forge.Secret{})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			t.Cleanup(r.Done)
			c := github.New(r, clock.NewManual(start), nil, tc.opts...)
			r.Expect(listArgv, testutil.Reply{Stdout: `[]`})
			if _, err := c.ListOpen(context.Background(), repo); err != nil {
				t.Fatal(err)
			}
			call := r.Calls()[0]
			if diff := cmp.Diff(tc.wantEnv, call.Env); diff != "" {
				t.Errorf("Env (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantSecrets, call.Secrets); diff != "" {
				t.Errorf("Secrets (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("SP-24_Authed_adds_the_token_to_a_command_of_its_own", func(t *testing.T) {
		got := github.Authed(runtime.Cmd{Argv: []string{"gh", "issue", verbList}, Env: []string{"A=1"}}, forge.NewSecret(token))
		want := runtime.Cmd{Argv: []string{"gh", "issue", verbList}, Env: []string{"A=1", github.TokenVar + "=" + token},
			Secrets: []string{github.TokenVar}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Authed (-want +got):\n%s", diff)
		}
	})
}
