package runtime_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/runtime"
)

const (
	ghVar   = "GH_TOKEN"
	ghPair  = ghVar + "=t"
	pathBin = "PATH=/bin"
)

func TestChildEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin", "HOME=/srv/fanin", "USER=fanin", "LOGNAME=fanin", "SHELL=/bin/sh", "LANG=C.UTF-8",
		"LC_ALL=C", "TZ=UTC", "TERM=dumb", "TMPDIR=/tmp", "XDG_CONFIG_HOME=/srv/fanin/.config",
		"SSL_CERT_FILE=/etc/ssl/certs.pem", "SSL_CERT_DIR=/etc/ssl/certs", "GIT_AUTHOR_NAME=fanin",
		"GIT_ASKPASS=/usr/bin/askpass", "FANIN_OWNER_TOKEN=owner-secret", "GITEA_TOKEN=gitea-secret",
		"GH_TOKEN=gh-secret", "ANTHROPIC_API_KEY=key", "LCX=no", "PATHX=no", "noequals",
	}
	kept := []string{
		"PATH=/usr/bin", "HOME=/srv/fanin", "USER=fanin", "LOGNAME=fanin", "SHELL=/bin/sh", "LANG=C.UTF-8",
		"LC_ALL=C", "TZ=UTC", "TERM=dumb", "TMPDIR=/tmp", "XDG_CONFIG_HOME=/srv/fanin/.config",
		"SSL_CERT_FILE=/etc/ssl/certs.pem", "SSL_CERT_DIR=/etc/ssl/certs", "GIT_AUTHOR_NAME=fanin",
	}
	secrets := []string{"FANIN_OWNER_TOKEN", "GITEA_TOKEN", ghVar, "GIT_SECRET"}
	for _, tc := range []struct {
		name    string
		base    []string
		extra   []string
		secrets []string
		want    []string
	}{
		{name: "SP-22_only_allowlisted_names_of_the_base", base: base, secrets: secrets, want: kept},
		{name: "SP-22_extra_is_appended", base: base, extra: []string{"FANIN_PROJECT=p", "GIT_LFS_SKIP_SMUDGE=1"},
			secrets: secrets, want: append(append([]string{}, kept...), "FANIN_PROJECT=p", "GIT_LFS_SKIP_SMUDGE=1")},
		{name: "SP-22_no_secrets_list_still_drops_unlisted_names", base: base, want: kept},
		{name: "SP-23_secret_in_extra_is_stripped", base: base, extra: []string{"GH_TOKEN=x", "FANIN_T=v"},
			secrets: secrets, want: append(append([]string{}, kept...), "FANIN_T=v")},
		{name: "SP-23_secret_on_the_allowlist_is_stripped", base: []string{"GIT_SECRET=s", pathBin},
			secrets: secrets, want: []string{pathBin}},
		{name: "SP-22_empty_base", extra: []string{"A=1"}, want: []string{"A=1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runtime.ChildEnv(tc.base, tc.extra, tc.secrets)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("ChildEnv (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCmdEnviron(t *testing.T) {
	base := []string{pathBin, "GH_TOKEN=inherited"}
	secrets := []string{ghVar, "FANIN_OWNER_TOKEN"}
	for _, tc := range []struct {
		name string
		cmd  runtime.Cmd
		want []string
	}{
		{name: "SP-23_token_in_own_env_is_stripped_without_allowance",
			cmd: runtime.Cmd{Env: []string{ghPair, "FANIN_OWNER_TOKEN=o"}}, want: []string{pathBin}},
		{name: "SP-23_allowed_secret_passes_for_this_call_only",
			cmd:  runtime.Cmd{Env: []string{ghPair, "FANIN_OWNER_TOKEN=o"}, Secrets: []string{ghVar}},
			want: []string{pathBin, ghPair}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, tc.cmd.Environ(base, secrets)); diff != "" {
				t.Errorf("Environ (-want +got):\n%s", diff)
			}
		})
	}
}
