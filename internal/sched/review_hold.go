package sched

import (
	"context"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// reviewRateLimited reports whether a failed review run of PR pr belongs to the account's rate hold: a rate limit
// starts or extends the hold, any other failure during an active hold is part of it. Either way a gate_retry is
// armed at the end of the hold (SCENARIOS GH-108).
func (s *GateControl) reviewRateLimited(ctx context.Context, p config.Project, run model.Run, pr int,
	cause error) (bool, error) {
	if deferred, err := s.host.deferForge(ctx, p, run, "#"+strconv.Itoa(pr), cause); err != nil || deferred {
		return deferred, err
	}
	return s.host.rateHeld(ctx, p, run, gate.TimerRetry)
}
