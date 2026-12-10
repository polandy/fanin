package main

import (
	"errors"
	"log/slog"
	"os"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	tokenFilePath = "/run/secrets/gitea"
	teaForge      = "tea"
	oldToken      = "old"
)

func tokenFileConfig() config.Config {
	return config.Config{
		Projects: []config.Project{{Name: "p", Loop: config.LoopFanin, Forge: teaForge}},
		Forges:   map[string]config.Forge{teaForge: {Kind: config.ForgeGitea, URL: "https://git.example.com", TokenFile: tokenFilePath}},
	}
}

// fileSystem is a fake token file store.
type fileSystem map[string]string

func (m fileSystem) read(p string) ([]byte, error) {
	if s, ok := m[p]; ok {
		return []byte(s), nil
	}
	return nil, os.ErrNotExist
}

func newTokenFileForges(t *testing.T, fs fileSystem) *forges {
	t.Helper()
	r := testutil.NewRecordingRunner(t)
	t.Cleanup(r.Done)
	f, err := newForges(tokenFileConfig(), r, func(string) string { return "" }, fs.read, clock.NewManual(t0), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestForgeTokenFileReload(t *testing.T) {
	t.Run("CR-13_a_changed_token_file_is_picked_up_on_reload", func(t *testing.T) {
		fs := fileSystem{tokenFilePath: oldToken + "\n"}
		f := newTokenFileForges(t, fs)
		if got := f.tokens[teaForge].Reveal(); got != oldToken {
			t.Fatalf("start token = %q, want old", got)
		}
		fs[tokenFilePath] = "rotated\n"
		if err := f.Check(tokenFileConfig()); err != nil {
			t.Fatal(err)
		}
		if got := f.tokens[teaForge].Reveal(); got != oldToken {
			t.Errorf("token after Check = %q, want old until Apply", got)
		}
		f.Apply(tokenFileConfig())
		if got := f.tokens[teaForge].Reveal(); got != "rotated" {
			t.Errorf("token after Apply = %q, want rotated", got)
		}
	})
	t.Run("CR-14_an_unreadable_token_file_fails_the_check_and_keeps_the_token", func(t *testing.T) {
		fs := fileSystem{tokenFilePath: oldToken}
		f := newTokenFileForges(t, fs)
		delete(fs, tokenFilePath)
		err := f.Check(tokenFileConfig())
		if !errors.Is(err, config.ErrTokenFile) {
			t.Fatalf("Check = %v, want config.ErrTokenFile", err)
		}
		f.Apply(tokenFileConfig())
		if got := f.tokens[teaForge].Reveal(); got != oldToken {
			t.Errorf("token = %q, want the running old one", got)
		}
	})
	t.Run("CR-14_an_unreadable_token_file_at_start_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		_, err := newForges(tokenFileConfig(), r, func(string) string { return "" }, fileSystem{}.read, clock.NewManual(t0), slog.New(slog.DiscardHandler))
		if !errors.Is(err, config.ErrTokenFile) {
			t.Errorf("newForges = %v, want config.ErrTokenFile", err)
		}
	})
}
