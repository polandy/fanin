package main

import (
	"cmp"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

// runKinds resolves a run's worker kind (the task's, else the project's) and that kind's runtime; a project that
// left the config or a kind without an entry leaves what it cannot name empty.
func runKinds(src config.Source) api.KindResolver {
	return func(project, taskKind string) (string, string) {
		cfg := src.Current()
		kind := taskKind
		if p, ok := cfg.Project(project); ok {
			kind = cmp.Or(taskKind, p.WorkerKind)
		}
		return kind, cfg.WorkerKinds[kind].Runtime
	}
}
