package main

import (
	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// prLinks links a project's PR on its forge; a project or forge that left the config links nothing (UI-11).
func prLinks(src config.Source) api.PRLinker {
	return func(project, repo string, pr int) string {
		cfg := src.Current()
		p, ok := cfg.Project(project)
		if !ok {
			return ""
		}
		f, ok := cfg.Forges[p.Forge]
		if !ok {
			return ""
		}
		return forge.PRURL(forge.Kind(f.Kind), f.URL, repo, pr)
	}
}
