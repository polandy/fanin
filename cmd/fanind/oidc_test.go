package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

func TestOIDCConfig(t *testing.T) {
	block := func(secretFile string) config.Config {
		return config.Config{OIDC: &config.OIDC{Issuer: "https://id.example.com", ClientID: "fanin",
			ClientSecretFile: secretFile, RedirectURL: "https://fanin.example.com/auth/callback",
			AllowedSubjects: []string{"abc"}, AllowedEmails: []string{"a@example.com"}}}
	}
	t.Run("UI-R06_no_block_leaves_sign_in_off", func(t *testing.T) {
		got, err := oidcOf(config.Config{})
		if err != nil || got != nil {
			t.Errorf("oidcOf = %+v, %v; want nil, nil", got, err)
		}
	})
	t.Run("UI-R06_the_block_and_the_secret_file_reach_the_api", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "secret")
		if err := os.WriteFile(file, []byte("  s3cret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := oidcOf(block(file))
		if err != nil {
			t.Fatalf("oidcOf: %v", err)
		}
		want := &api.OIDC{Issuer: "https://id.example.com", ClientID: "fanin", ClientSecret: "s3cret",
			RedirectURL: "https://fanin.example.com/auth/callback", AllowedSubjects: []string{"abc"},
			AllowedEmails: []string{"a@example.com"}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("oidcOf (-want +got):\n%s", diff)
		}
	})
	t.Run("UI-R06_a_missing_or_empty_secret_file_is_an_error", func(t *testing.T) {
		dir := t.TempDir()
		empty := filepath.Join(dir, "empty")
		if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{filepath.Join(dir, "missing"), empty} {
			_, err := oidcOf(block(file))
			if err == nil || !errors.Is(err, errOIDCSecret) {
				t.Errorf("oidcOf(%s) = %v, want errOIDCSecret", file, err)
			}
		}
	})
}
