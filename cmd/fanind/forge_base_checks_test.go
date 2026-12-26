package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// commitForge answers the checks of one commit and records what was asked.
type commitForge struct {
	forge.Forge
	asked string
}

func (f *commitForge) CommitChecks(_ context.Context, repo, sha string) ([]forge.Check, error) {
	f.asked = repo + "@" + sha
	return []forge.Check{{Name: "ci", State: forge.CheckSuccess}}, nil
}

func TestForgesChecksOn(t *testing.T) {
	ctx := context.Background()
	t.Run("BR-18_reads_the_commit_of_the_origin_repo", func(t *testing.T) {
		f := &commitForge{}
		fs, p := assetRig(t, f, 1)
		got, err := fs.ChecksOn(ctx, p, "abc1234")
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]forge.Check{{Name: "ci", State: forge.CheckSuccess}}, got); diff != "" {
			t.Errorf("checks (-want +got):\n%s", diff)
		}
		if want := prRepo + "@abc1234"; f.asked != want {
			t.Errorf("asked = %q, want %q", f.asked, want)
		}
	})
	t.Run("BR-18_a_forge_without_commit_checks_is_refused", func(t *testing.T) {
		fs, p := assetRig(t, &requiredForge{}, 0)
		if _, err := fs.ChecksOn(ctx, p, "abc1234"); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
	t.Run("BR-18_an_unknown_project_is_an_error", func(t *testing.T) {
		fs, _ := assetRig(t, &commitForge{}, 0)
		if _, err := fs.ChecksOn(ctx, config.Project{Name: pushUnknown}, "abc1234"); !errors.Is(err, forge.ErrUnknownProject) {
			t.Errorf("err = %v, want ErrUnknownProject", err)
		}
	})
}
