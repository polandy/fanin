package api

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/deploy"
)

// headSection sets the drains, leases, milestones and the deploy record.
func (s *Server) headSection(ctx context.Context, snap *wire.Snapshot) error {
	src := s.Source()
	deployDrain, on, err := src.DeployDrain(ctx)
	if err != nil {
		return fmt.Errorf("read the deploy drain: %w", err)
	}
	if on {
		snap.Drain.Deploy = &wire.DeployDrain{Since: deployDrain.Since, Until: deployDrain.Until}
	}
	leases, err := src.Leases(ctx)
	if err != nil {
		return fmt.Errorf("read leases: %w", err)
	}
	for _, l := range leases {
		snap.Leases = append(snap.Leases, wire.Lease{Project: l.Project, TaskID: string(l.TaskID), Kind: string(l.Kind),
			Subject: l.Subject, TakenAt: l.TakenAt, ExpiresAt: l.ExpiresAt})
	}
	if snap.Milestones, err = snapshotMilestones(ctx, s); err != nil {
		return err
	}
	if s.cfg.StateDir == "" {
		return nil
	}
	rec, err := deploy.Read(s.cfg.StateDir)
	if err != nil {
		return err
	}
	pending, err := pendingTasks(ctx, src, rec)
	if err != nil {
		return err
	}
	snap.Deploy = &wire.Deploy{Running: snap.Commit, Merged: rec.Merged, Deployed: rec.Deployed, DeployedAt: rec.DeployedAt,
		Behind: deploy.Behind(snap.Commit, rec), Pending: pending}
	return nil
}
