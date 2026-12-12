package main

import (
	"context"
	"sync"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// forgeLinks links a project's references on its forge (UI-29); a project or forge that left the config links
// nothing. Without a repo from a verdict it reads the origin of the checkout once per project.
func forgeLinks(src config.Source, originRepo func(context.Context, config.Project) (string, error)) api.ForgeLinker {
	var mu sync.Mutex
	origins := map[string]string{}
	return func(ctx context.Context, project, repo string) forge.Links {
		cfg := src.Current()
		p, ok := cfg.Project(project)
		if !ok {
			return forge.Links{}
		}
		f, ok := cfg.Forges[p.Forge]
		if !ok {
			return forge.Links{}
		}
		if repo == "" {
			mu.Lock()
			defer mu.Unlock()
			if repo = origins[p.Path]; repo == "" {
				var err error
				if repo, err = originRepo(ctx, p); err != nil {
					return forge.Links{}
				}
				origins[p.Path] = repo
			}
		}
		return forge.NewLinks(forge.Kind(f.Kind), f.URL, repo)
	}
}
