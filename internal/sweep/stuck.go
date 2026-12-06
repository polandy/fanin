// Package sweep is the front end to the reaper (SCENARIOS SW-6 to SW-16): it lists the resources the reaper could not
// remove (SW-14) and the worktrees of a host (SW-5). It deletes nothing; the reaper owns every removal.
package sweep

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// Resources reads the open resources of a project; *store.Store is the real one.
type Resources interface {
	OpenResources(ctx context.Context, project string) ([]model.Resource, error)
}

// Stuck returns the open resources of the projects that carry a last_error, per project in registration order. An
// unreadable store is an error, never an empty list.
func Stuck(ctx context.Context, src Resources, projects []string) ([]model.Resource, error) {
	var out []model.Resource
	for _, p := range projects {
		open, err := src.OpenResources(ctx, p)
		if err != nil {
			return nil, fmt.Errorf("sweep: read the open resources of %s: %w", p, err)
		}
		for _, r := range open {
			if r.LastError != "" {
				out = append(out, r)
			}
		}
	}
	return out, nil
}
