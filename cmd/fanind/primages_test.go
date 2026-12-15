package main

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// originURL is the origin of the asset rig's checkout, repo prRepo.
const originURL = "git@github.com:o/r.git\n"

// assetForge is a forge that hosts PR images and records the request.
type assetForge struct {
	forge.Forge
	got forge.AssetsRequest
}

func (f *assetForge) PushAssets(_ context.Context, req forge.AssetsRequest) (forge.AssetsResult, error) {
	f.got = req
	return forge.AssetsResult{Commit: "c0ffee", URLs: []string{"u"}}, nil
}

// assetRig builds forges around client f, expecting reads origin reads.
func assetRig(t *testing.T, f forge.Forge, reads int) (*forges, config.Project) {
	t.Helper()
	res, err := forge.NewResolver(map[string]forge.Named{"f": {Kind: forge.KindGitHub, Client: f}},
		map[string]string{project: "f"})
	if err != nil {
		t.Fatal(err)
	}
	r := testutil.NewRecordingRunner(t)
	t.Cleanup(r.Done)
	for range reads {
		r.Expect([]string{gitBin, "-C", readsDir, gitRemote, gitGetURL, gitOrigin}, testutil.Reply{Stdout: originURL})
	}
	return &forges{res: res, runner: r}, config.Project{Name: project, Path: readsDir, Base: baseBranch}
}

// TestForgesPushAssets covers SCENARIOS AF-6 and AF-7: the push reaches the project's repo, a forge without
// image hosting is refused before any call.
func TestForgesPushAssets(t *testing.T) {
	ctx := context.Background()
	req := forge.AssetsRequest{Branch: "assets/pr-7-x", Files: []forge.AssetFile{{Name: "a.png"}}}
	t.Run("AF-6_pushes_to_the_origin_repo", func(t *testing.T) {
		f := &assetForge{}
		fs, p := assetRig(t, f, 1)
		got, err := fs.PushAssets(ctx, p, req)
		if err != nil || got.Commit != "c0ffee" || f.got.Repo != prRepo || f.got.Branch != req.Branch {
			t.Errorf("PushAssets = %+v, %v (request %+v); want commit c0ffee on o/r", got, err, f.got)
		}
	})
	t.Run("AF-7_forge_without_image_hosting", func(t *testing.T) {
		fs, p := assetRig(t, &requiredForge{}, 0)
		if _, err := fs.PushAssets(ctx, p, req); !errors.Is(err, forge.ErrNoAssets) {
			t.Errorf("err = %v, want ErrNoAssets", err)
		}
	})
	t.Run("AF-7_unknown_project", func(t *testing.T) {
		fs, p := assetRig(t, &assetForge{}, 0)
		p.Name = "nope"
		if _, err := fs.PushAssets(ctx, p, req); !errors.Is(err, forge.ErrUnknownProject) {
			t.Errorf("err = %v, want ErrUnknownProject", err)
		}
	})
	t.Run("AF-8_unreadable_origin", func(t *testing.T) {
		res, err := forge.NewResolver(map[string]forge.Named{"f": {Kind: forge.KindGitHub, Client: &assetForge{}}},
			map[string]string{project: "f"})
		if err != nil {
			t.Fatal(err)
		}
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		r.Expect([]string{gitBin, "-C", readsDir, gitRemote, gitGetURL, gitOrigin}, testutil.Reply{ExitCode: 2, Stderr: "no remote"})
		fs := &forges{res: res, runner: r}
		if _, err := fs.PushAssets(ctx, config.Project{Name: project, Path: readsDir}, req); err == nil {
			t.Error("PushAssets = nil, want the origin error")
		}
	})
}
