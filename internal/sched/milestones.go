package sched

import "context"

// Milestones advances the projects' open milestones; *milestone.Service is the real one.
type Milestones interface {
	Advance(ctx context.Context) error
}
