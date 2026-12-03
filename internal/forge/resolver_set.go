package forge

import (
	"fmt"
	"maps"
	"slices"
	"sync"
)

// setMu guards every resolver's project map against a reload while a route reads it.
var setMu sync.RWMutex

// SetProjects replaces the forge name of each project after a config reload (SCENARIOS CR-8). A project that
// names a forge without a client is ErrInvalidRequest and the old set stays: forge clients are built at start.
func (r *Resolver) SetProjects(projects map[string]string) error {
	for _, project := range slices.Sorted(maps.Keys(projects)) {
		if _, ok := r.forges[projects[project]]; !ok {
			return fmt.Errorf("%w: project %q names forge %q, which has no client; restart fanind to build it",
				ErrInvalidRequest, project, projects[project])
		}
	}
	setMu.Lock()
	defer setMu.Unlock()
	r.projects = projects
	return nil
}

// forgeOf is project's forge name under the reload lock.
func (r *Resolver) forgeOf(project string) (string, bool) {
	setMu.RLock()
	defer setMu.RUnlock()
	name, ok := r.projects[project]
	return name, ok
}
