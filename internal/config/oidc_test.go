package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const oidcYAML = "oidc:\n  issuer: https://id.example.com\n  client_id: fanin-web\n" +
	"  client_secret_file: /etc/fanin/oidc-secret\n  redirect_url: https://fanin.example.com/auth/callback\n"

func TestOIDC(t *testing.T) {
	t.Run("UI-R06_off_without_the_block", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.OIDC != nil {
			t.Errorf("OIDC = %+v, want nil", cfg.OIDC)
		}
	})
	t.Run("UI-R06_block_is_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + oidcYAML +
			"  allowed_subjects: [abc]\n  allowed_emails: [a@example.com]\n"}))
		want := &OIDC{Issuer: "https://id.example.com", ClientID: "fanin-web", ClientSecretFile: "/etc/fanin/oidc-secret",
			RedirectURL: "https://fanin.example.com/auth/callback", AllowedSubjects: []string{"abc"},
			AllowedEmails: []string{"a@example.com"}}
		if diff := cmp.Diff(want, cfg.OIDC); diff != "" {
			t.Errorf("OIDC (-want +got):\n%s", diff)
		}
	})
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"nobody_allowed", oidcYAML, []string{oidcPtr}},
		{"empty_allowed_list", oidcYAML + "  allowed_emails: []\n", []string{"/oidc/allowed_emails"}},
		{"missing_issuer", "oidc:\n  client_id: f\n  client_secret_file: /s\n  redirect_url: https://x.example/auth/callback\n  allowed_emails: [a@b.c]\n",
			[]string{oidcPtr, "issuer"}},
		{"unknown_key_inline_secret", oidcYAML + "  allowed_emails: [a@b.c]\n  client_secret: inline\n", []string{oidcPtr, "client_secret"}},
		{"http_issuer", strings.Replace(oidcYAML, "https://id.example.com", "http://id.example.com", 1) +
			"  allowed_emails: [a@b.c]\n", []string{"/oidc/issuer", "http://id.example.com", ruleOIDC}},
		{"relative_secret_file", strings.Replace(oidcYAML, "/etc/fanin/oidc-secret", "oidc-secret", 1) +
			"  allowed_emails: [a@b.c]\n", []string{"/oidc/client_secret_file", "oidc-secret", ruleOIDC}},
		{"redirect_elsewhere", strings.Replace(oidcYAML, "/auth/callback", "/cb", 1) + "  allowed_emails: [a@b.c]\n",
			[]string{"/oidc/redirect_url", "/cb", ruleOIDC}},
	} {
		t.Run("UI-R06_"+tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + tc.body})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range append([]string{fileFanin}, tc.want...) {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

// UI-R06: oidc is built once at start, so a reload keeps the old block.
func TestKeepRestartOnlyOIDC(t *testing.T) {
	old, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + oidcYAML + "  allowed_emails: [a@b.c]\n"}))
	next := sameDir(t, old, baseTree())
	if got := KeepRestartOnly(next, old); got.OIDC == nil {
		t.Error("KeepRestartOnly dropped the running oidc block")
	}
	if d := Diff(old, next); !cmp.Equal(d, []Change{{Key: "oidc", Class: ClassRestart}}) {
		t.Errorf("Diff = %v, want oidc as restart-only", d)
	}
}

// oidcPtr is the JSON pointer of the oidc block in a config error.
const oidcPtr = "/oidc"
