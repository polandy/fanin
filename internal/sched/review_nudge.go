package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The re-reads of a PR whose review was already nudged on its head (SCENARIOS GH-10).
const (
	// ReviewRepoll is how long the gate waits before it reads a PR again whose review was already nudged on its head.
	ReviewRepoll = 30 * time.Second
	// ReviewRepolls is how often the gate reads again before the task pauses for the owner.
	ReviewRepolls = 20
)

// reviewNudged is the head and review text of a run's last review nudge and the nudges skipped for it since.
type reviewNudged struct {
	key   string
	skips int
}

// reviewKey names a review text on a PR head.
func reviewKey(head, text string) string {
	sum := sha256.Sum256([]byte(text))
	return head + ":" + hex.EncodeToString(sum[:])
}

// arbiterRules reports whether the arbiter of task id is ruling in this process.
func (s *GateControl) arbiterRules(id model.TaskID) bool {
	for _, a := range s.host.inflightLeases() {
		if l := a.lease; l.TaskID == id && l.Kind == model.LeaseReview && l.Subject == arbiterSubject {
			return true
		}
	}
	return false
}

// acceptedOrArbiter reports whether a red review needs no nudge: the owner accepted it, or the arbiter still rules on it.
func (s *GateControl) acceptedOrArbiter(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (bool, error) {
	if done, err := s.host.acceptedReview(ctx, p, run, pr, res); done || err != nil {
		return done, err
	}
	return s.awaitArbiter(ctx, p, run, pr)
}

// awaitArbiter holds the nudge while the arbiter of the task rules: it keeps the task gating and reads its PR again
// later, since the ruling decides whether the worker is sent back (SCENARIOS OC-50).
func (s *GateControl) awaitArbiter(ctx context.Context, p config.Project, run model.Run, pr int) (held bool, err error) {
	if !s.arbiterRules(run.TaskID) {
		return false, nil
	}
	s.host.gateStates()[run.TaskID] = gate.State{}
	_, err = storeTimers{s.d.Store}.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerPoll,
		DueAt: s.d.Clock.Now().Add(ReviewRepoll)})
	if err != nil {
		return true, fmt.Errorf("sched: read #%d of %s again: %w", pr, run.TaskID, err)
	}
	return true, nil
}

// repoll keeps the task gating and reads its PR again later: the review it nudged on this head is not nudged
// twice. After ReviewRepolls reads without news the task pauses with detail.
func (s *GateControl) repoll(ctx context.Context, p config.Project, run model.Run, pr int, detail string) error {
	n := s.nudgedReview[run.ID]
	n.skips++
	s.nudgedReview[run.ID] = n
	if n.skips > ReviewRepolls {
		return s.host.pauseReview(ctx, p, run, model.StopOther, detail)
	}
	s.host.gateStates()[run.TaskID] = gate.State{}
	_, err := storeTimers{s.d.Store}.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerPoll,
		DueAt: s.d.Clock.Now().Add(ReviewRepoll)})
	if err != nil {
		return fmt.Errorf("sched: read #%d of %s again: %w", pr, run.TaskID, err)
	}
	return nil
}
