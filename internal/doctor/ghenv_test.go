//go:build integration && linux

package doctor_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// fakeGh records the names of its environment in the returned log and answers every call with success.
func fakeGh(t *testing.T) (bin, log string) {
	t.Helper()
	bin, log = t.TempDir(), filepath.Join(t.TempDir(), "names")
	script := "#!/bin/sh\nenv | cut -d= -f1 >> '" + log + "'\necho '[\"fanin/review\"]'\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func runGh(t *testing.T, tokenSet bool) (names []string, res []doctor.Result) {
	t.Helper()
	bin, log := fakeGh(t)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("SHELL_ONLY_SECRET", "x")
	t.Setenv("GH_TOKEN", "caller-shell-token")
	getenv := func(n string) string {
		if n == "GH_TOKEN" && tokenSet {
			return ghToken
		}
		return ""
	}
	res = doctor.Run(context.Background(), doctor.Deps{ConfigDir: writeConfig(t, nil), Runner: exec.Runner{}, Getenv: getenv,
		FindInPath: func(name, _ string) (string, error) { return "/unit/bin/" + name, nil }})
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("fake gh was never called: %v", err)
	}
	return strings.Fields(string(b)), res
}

func TestGhEnv(t *testing.T) {
	t.Run("token_env_set_gh_sees_GH_TOKEN", func(t *testing.T) {
		names, res := runGh(t, true)
		if !slices.Contains(names, "GH_TOKEN") {
			t.Errorf("gh env names %v lack GH_TOKEN", names)
		}
		if r := find(t, res, doctor.CheckForgeAuth, "alpha"); r.Status != doctor.OK {
			t.Errorf("forge-auth = %+v, want ok", r)
		}
	})
	t.Run("token_env_unset_warns_by_name_and_gh_has_no_GH_TOKEN", func(t *testing.T) {
		names, res := runGh(t, false)
		if slices.Contains(names, "GH_TOKEN") {
			t.Errorf("gh env names %v hold GH_TOKEN", names)
		}
		r := find(t, res, doctor.CheckForgeAuth, "alpha")
		if r.Status != doctor.Warn || !strings.Contains(r.Detail, "$GH_TOKEN") || !strings.Contains(r.Detail, "own login") {
			t.Errorf("forge-auth = %+v, want a warning naming $GH_TOKEN and gh's own login", r)
		}
		if strings.Contains(r.Detail, "caller-shell-token") {
			t.Errorf("detail leaks a value: %q", r.Detail)
		}
	})
	t.Run("unrelated_caller_variable_never_reaches_gh", func(t *testing.T) {
		names, _ := runGh(t, true)
		if slices.Contains(names, "SHELL_ONLY_SECRET") {
			t.Errorf("gh env names %v hold SHELL_ONLY_SECRET", names)
		}
	})
}
