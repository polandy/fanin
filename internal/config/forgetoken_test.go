package config

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// TestForgeTokenCR13 covers SCENARIOS CR-13: a forge's token comes from token_file when set, else from token_env;
// the file is re-read on every call and its surrounding whitespace is dropped.
func TestForgeTokenCR13(t *testing.T) {
	env := func(k string) string { return map[string]string{"GH_TOKEN": "from-env"}[k] }
	files := map[string]string{ghTokenPath: "from-file\n"}
	read := func(p string) ([]byte, error) {
		if b, ok := files[p]; ok {
			return []byte(b), nil
		}
		return nil, os.ErrNotExist
	}
	t.Run("CR-13_token_file_is_read_and_trimmed", func(t *testing.T) {
		got, err := Forge{TokenFile: ghTokenPath}.Token(env, read)
		if err != nil || got != "from-file" {
			t.Errorf("Token = %q, %v; want from-file", got, err)
		}
	})
	t.Run("CR-13_a_changed_file_gives_the_new_token", func(t *testing.T) {
		files[ghTokenPath] = "rotated\n"
		got, err := Forge{TokenFile: ghTokenPath}.Token(env, read)
		if err != nil || got != "rotated" {
			t.Errorf("Token = %q, %v; want rotated", got, err)
		}
	})
	t.Run("CR-13_token_env_is_read_from_the_environment", func(t *testing.T) {
		got, err := Forge{TokenEnv: "GH_TOKEN"}.Token(env, read)
		if err != nil || got != "from-env" {
			t.Errorf("Token = %q, %v; want from-env", got, err)
		}
	})
	t.Run("CR-14_an_unreadable_token_file_is_ErrTokenFile_naming_the_path", func(t *testing.T) {
		_, err := Forge{TokenFile: "/run/secrets/missing"}.Token(env, read)
		if !errors.Is(err, ErrTokenFile) || !strings.Contains(err.Error(), "/run/secrets/missing") {
			t.Errorf("Token error = %v, want ErrTokenFile naming the path", err)
		}
	})
	t.Run("CR-14_an_empty_token_file_is_ErrTokenFile", func(t *testing.T) {
		files["/run/secrets/empty"] = " \n"
		_, err := Forge{TokenFile: "/run/secrets/empty"}.Token(env, read)
		if !errors.Is(err, ErrTokenFile) {
			t.Errorf("Token error = %v, want ErrTokenFile", err)
		}
	})
}

// ghTokenPath is the token_file of the tests.
const ghTokenPath = "/run/secrets/gh"

// giteaForge keeps the base tree's beta project resolvable.
const giteaForge = "  gitea:\n    kind: gitea\n    url: https://git.example.com\n    token_env: GITEA_TOKEN\n"

// TestForgeTokenSourceCR15 covers SCENARIOS CR-15: a forge names exactly one of token_env and token_file.
func TestForgeTokenSourceCR15(t *testing.T) {
	tests := []struct {
		name   string
		forges string
		ok     bool
	}{
		{"CR-15_token_file_alone_is_valid", "forges:\n  github:\n    kind: github\n    token_file: /run/secrets/gh\n", true},
		{"CR-15_both_are_refused", "forges:\n  github:\n    kind: github\n    token_env: GH_TOKEN\n    token_file: /run/secrets/gh\n", false},
		{"CR-15_neither_is_refused", "forges:\n  github:\n    kind: github\n", false},
		{"CR-15_a_relative_token_file_is_refused", "forges:\n  github:\n    kind: github\n    token_file: gh.token\n", false},
	}
	// see SCENARIOS CR-15
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileForges: tc.forges + giteaForge}))
			_, err := Load(dir)
			if tc.ok != (err == nil) {
				t.Errorf("Load error = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}
