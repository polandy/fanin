package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// PushAssets pushes req to p's repo on its forge; a forge that hosts no images is forge.ErrNoAssets (SCENARIOS AF-6).
func (f *forges) PushAssets(ctx context.Context, p config.Project, req forge.AssetsRequest) (forge.AssetsResult, error) {
	client, kind, err := f.res.For(p.Name)
	if err != nil {
		return forge.AssetsResult{}, err
	}
	host, ok := client.(forge.AssetHost)
	if !ok {
		return forge.AssetsResult{}, fmt.Errorf("%w: project %s is on a %s forge; link the images some other way, or "+
			"leave them out of the PR body", forge.ErrNoAssets, p.Name, kind)
	}
	if req.Repo, err = f.repo(ctx, p); err != nil {
		return forge.AssetsResult{}, err
	}
	return host.PushAssets(ctx, req)
}
