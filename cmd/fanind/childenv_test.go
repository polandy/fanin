package main

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const ghToken = "ghp_fake_forge_token"

// tokenForge is a GitHub client that holds a token.
type tokenForge struct {
	listForge
	token forge.Secret
}

func (f tokenForge) Authed(cmd runtime.Cmd) runtime.Cmd { return github.Authed(cmd, f.token) }

func TestChildSecrets(t *testing.T) {
	t.Run("SP-25_the_secrets_list_names_the_owner_and_forge_tokens_and_GH_TOKEN", func(t *testing.T) {
		cfg, err := config.Load(faninConfig(t))
		if err != nil {
			t.Fatal(err)
		}
		want := []string{github.TokenVar, tokenEnv}
		if diff := cmp.Diff(want, childSecrets(cfg)); diff != "" {
			t.Errorf("childSecrets (-want +got):\n%s", diff)
		}
	})
	t.Run("SP-25_empty_config_adds_only_GH_TOKEN", func(t *testing.T) {
		if diff := cmp.Diff([]string{github.TokenVar}, childSecrets(config.Config{})); diff != "" {
			t.Errorf("childSecrets (-want +got):\n%s", diff)
		}
	})
}

func TestForgeToken(t *testing.T) {
	cfg, err := config.Load(faninConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"GH_TOKEN": ghToken}
	t.Run("SP-24_the_GitHub_client_passes_its_token_env_to_gh", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		f, err := newForges(cfg, r, func(k string) string { return env[k] }, os.ReadFile, clock.NewManual(t0), slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		client, _, err := f.res.For(projectBeta)
		if err != nil {
			t.Fatal(err)
		}
		r.Expect([]string{"gh", "pr", "list", ghRepoFlag, "o/r", "--state", "open", "--limit", "1000", ghJSONFlag,
			"number,title,url,state,headRefName,headRefOid,baseRefName,isCrossRepository"}, testutil.Reply{Stdout: `[]`})
		if _, err := client.ListOpen(context.Background(), "o/r"); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{github.TokenVar + "=" + ghToken}, r.Calls()[0].Env); diff != "" {
			t.Errorf("gh Env (-want +got):\n%s", diff)
		}
	})
	t.Run("SP-24_the_picker_issue_read_passes_the_token", func(t *testing.T) {
		rd, r := readsFor(t, forge.KindGitHub, tokenForge{token: forge.NewSecret(ghToken)})
		r.Expect(lsRemote, testutil.Reply{})
		r.Expect(issueArg, testutil.Reply{Stdout: `[]`})
		if _, err := rd.Taken(context.Background(), pick.Request{Project: project, Forge: pick.ForgeGitHub, Dir: readsDir}); err != nil {
			t.Fatal(err)
		}
		calls := r.Calls()
		got := calls[len(calls)-1]
		if diff := cmp.Diff([]string{github.TokenVar + "=" + ghToken}, got.Env); diff != "" {
			t.Errorf("gh issue list Env (-want +got):\n%s", diff)
		}
		r.Done()
	})
}
