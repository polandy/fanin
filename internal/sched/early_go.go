package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// earlyGo is why a go given before the ready verdict of its head ends once that head has an owner finding.
const earlyGo goEnd = "it was given before the head was ready for the go, so it covers no owner finding"

// goCovers says whether the newest go of task id covers the owner findings of its head: it was given on a verdict ready
// for the go on that head (SCENARIOS MG-51).
func (s *GateControl) goCovers(ctx context.Context, id model.TaskID) (bool, error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read what the go of %s covers: %w", id, err)
	}
	return f.GoCovers, nil
}

// endEarlyGo ends the standing go of run's task when res has an owner finding the go was given too early to cover.
func (s *GateControl) endEarlyGo(ctx context.Context, p config.Project, run model.Run, res gate.Result) error {
	if len(ownerFindings(res)) == 0 || !s.host.standingGo(run.TaskID, res.Head) {
		return nil
	}
	covers, err := s.goCovers(ctx, run.TaskID)
	if err != nil || covers {
		return err
	}
	return s.host.endGo(ctx, p, run, res.Head, earlyGo)
}
