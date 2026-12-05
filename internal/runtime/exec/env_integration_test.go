//go:build integration && linux

package exec_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// fakeTokens are set in the test process like fanind's EnvironmentFile sets the real ones.
var fakeTokens = map[string]string{
	"FANIN_OWNER_TOKEN": "owner-secret-value", "GH_TOKEN": "gh-secret-value",
	"GITEA_TOKEN": "gitea-secret-value", "GIT_FORGE_TOKEN": "git-secret-value",
}

func setTokens(t *testing.T) []string {
	t.Helper()
	names := make([]string, 0, len(fakeTokens))
	for k, v := range fakeTokens {
		t.Setenv(k, v)
		names = append(names, k)
	}
	return names
}

// assertNoTokens fails for any fake token name or value in the child's env output.
func assertNoTokens(t *testing.T, out string, allowed ...string) {
	t.Helper()
	for k, v := range fakeTokens {
		if slices.Contains(allowed, k) {
			continue
		}
		if strings.Contains(out, k+"=") || strings.Contains(out, v) {
			t.Errorf("child env holds %s:\n%s", k, out)
		}
	}
}

func TestChildSeesNoTokens(t *testing.T) {
	secrets := setTokens(t)
	t.Setenv("LANG", "C.UTF-8")
	t.Run("SP-22_run_without_own_env", func(t *testing.T) {
		res, err := exec.Runner{Secrets: secrets}.Run(context.Background(), runtime.Cmd{Argv: []string{"env"}, Timeout: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		out := string(res.Stdout)
		assertNoTokens(t, out)
		for _, want := range []string{"PATH=", "LANG=C.UTF-8"} {
			if !strings.Contains(out, want) {
				t.Errorf("child env lacks %s:\n%s", want, out)
			}
		}
	})
	t.Run("SP-23_token_in_own_env_is_stripped", func(t *testing.T) {
		res, err := exec.Runner{Secrets: secrets}.Run(context.Background(), runtime.Cmd{Argv: []string{"env"},
			Env: []string{"GH_TOKEN=gh-secret-value", "FANIN_T=v"}, Timeout: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		out := string(res.Stdout)
		assertNoTokens(t, out)
		if !strings.Contains(out, "FANIN_T=v") {
			t.Errorf("child env lacks FANIN_T:\n%s", out)
		}
	})
	t.Run("SP-23_allowed_token_reaches_the_call", func(t *testing.T) {
		res, err := exec.Runner{Secrets: secrets}.Run(context.Background(), runtime.Cmd{Argv: []string{"env"},
			Env: []string{"GH_TOKEN=gh-secret-value"}, Secrets: []string{"GH_TOKEN"}, Timeout: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		out := string(res.Stdout)
		assertNoTokens(t, out, "GH_TOKEN")
		if !strings.Contains(out, "GH_TOKEN=gh-secret-value") {
			t.Errorf("child env lacks the allowed GH_TOKEN:\n%s", out)
		}
	})
	t.Run("SP-22_stream", func(t *testing.T) {
		lines, err := exec.Streamer{Secrets: secrets}.Stream(t.Context(), runtime.Cmd{Argv: []string{"env"},
			Env: []string{"FANIN_OWNER_TOKEN=owner-secret-value"}})
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for l := range lines {
			b.WriteString(l + "\n")
		}
		out := b.String()
		assertNoTokens(t, out)
		if !strings.Contains(out, "PATH=") {
			t.Errorf("streamed env lacks PATH:\n%s", out)
		}
	})
}
