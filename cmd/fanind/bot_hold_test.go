package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// autoForge records the auto-merge calls it gets.
type autoForge struct {
	forge.Forge
	calls []string
}

func (f *autoForge) BotPRs(_ context.Context, repo string) ([]forge.BotPR, error) {
	f.calls = append(f.calls, "list "+repo)
	return []forge.BotPR{{Number: 7}}, nil
}

func (f *autoForge) DisableAutoMerge(_ context.Context, repo string, n int) error {
	f.calls = append(f.calls, fmt.Sprintf("disable %s#%d", repo, n))
	return nil
}

func (f *autoForge) RestoreAutoMerge(_ context.Context, repo string, n int, am forge.AutoMerge) error {
	f.calls = append(f.calls, fmt.Sprintf("restore %s#%d %s", repo, n, am.Method))
	return nil
}

// see SCENARIOS MG-38
func TestForgesBotMerges(t *testing.T) {
	ctx := context.Background()
	all := func(fs *forges, p config.Project) []error {
		_, err := fs.BotPRs(ctx, p)
		return []error{err, fs.DisableAutoMerge(ctx, p, 7),
			fs.RestoreAutoMerge(ctx, p, 7, forge.AutoMerge{Method: forge.MethodRebase})}
	}
	t.Run("MG-38_the_calls_reach_the_origin_repo", func(t *testing.T) {
		f := &autoForge{}
		fs, p := assetRig(t, f, 3)
		if err := errors.Join(all(fs, p)...); err != nil {
			t.Fatal(err)
		}
		want := []string{"list " + prRepo, "disable " + prRepo + "#7", "restore " + prRepo + "#7 REBASE"}
		if !slices.Equal(f.calls, want) {
			t.Errorf("calls = %q, want %q", f.calls, want)
		}
	})
	t.Run("MG-38_a_forge_without_auto_merge_settings_is_refused_before_any_call", func(t *testing.T) {
		fs, p := assetRig(t, &requiredForge{}, 0)
		for _, err := range all(fs, p) {
			if !errors.Is(err, forge.ErrNoAutoMerges) {
				t.Errorf("err = %v, want ErrNoAutoMerges", err)
			}
		}
	})
	t.Run("MG-38_an_unknown_project_is_an_error", func(t *testing.T) {
		fs, _ := assetRig(t, &autoForge{}, 0)
		for _, err := range all(fs, config.Project{Name: pushUnknown}) {
			if !errors.Is(err, forge.ErrUnknownProject) {
				t.Errorf("err = %v, want ErrUnknownProject", err)
			}
		}
	})
}
