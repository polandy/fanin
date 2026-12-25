package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// The words of a forge outage met by a review, a verify or the catch-up before them (SCENARIOS GH-112, GH-113).
const (
	// ForgeOutageDetail leads the owner detail of an outage past gate.network_outage.
	ForgeOutageDetail = "forge unreachable since "
	// ForgeOutageRetry is logged when such a step waits out an outage; no attempt is counted.
	ForgeOutageRetry = "sched: forge unreachable, trying again later"
)

// forgeOutage reports whether err is a forge network failure; a rate limit has its own wait.
func forgeOutage(err error) bool {
	_, limited := forge.RateLimitUntil(err)
	return forge.Transient(err) && !limited
}

// outageWait counts one network failure of task id in down and returns when to try again: gate.RetryInterval
// doubling, capped at gate.NetworkBackoffMax. Once gate.network_outage is spent it drops the entry and returns spent.
func (s *Scheduler) outageWait(p config.Project, down map[model.TaskID]netOutage, id model.TaskID,
	cause error) (due time.Time, spent error) {
	now := s.d.Clock.Now()
	out, ok := down[id]
	if !ok {
		out.since = now
	}
	out.fails++
	ends := out.since.Add(p.Gate.NetworkOutage.Std())
	if !now.Before(ends) {
		delete(down, id)
		return time.Time{}, fmt.Errorf("%d reads over %s, gate.network_outage is %s: %w", out.fails, now.Sub(out.since),
			p.Gate.NetworkOutage.Std(), cause)
	}
	down[id] = out
	return now.Add(min(gate.RetryInterval<<(out.fails-1), gate.NetworkBackoffMax, ends.Sub(now))), nil
}

// agentOutage is outageWait for a review, a verify or the catch-up of head of run's task; detail is set once the
// outage is spent and is what the owner is asked.
func (s *Scheduler) agentOutage(ctx context.Context, p config.Project, run model.Run, head string,
	cause error) (due time.Time, detail string) {
	since := s.d.Clock.Now()
	if out, ok := s.agentDown[run.TaskID]; ok && out.head == head {
		since = out.since
	} else {
		delete(s.agentDown, run.TaskID)
	}
	due, spent := s.outageWait(p, s.agentDown, run.TaskID, cause)
	if spent != nil {
		return due, ForgeOutageDetail + since.UTC().Format(forge.RateLimitClockFormat) + ": " + spent.Error()
	}
	out := s.agentDown[run.TaskID]
	out.head = head
	s.agentDown[run.TaskID] = out
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, ForgeOutageRetry, "until", due, "err", cause)
	return due, ""
}

// agentOutages is the live map of the forge outages each task's reviews, verifies and catch-ups met.
func (s *Scheduler) agentOutages() map[model.TaskID]netOutage { return s.agentDown }

// forgetAgentFails drops the failed reviews and the forge outage of an ended task.
func (s *Scheduler) forgetAgentFails(id model.TaskID) {
	delete(s.reviewFails, id)
	delete(s.agentDown, id)
}

// reviewOutage ends a review that met a forge outage without counting it: it runs again after the wait, and the
// owner is asked, without a project hold, once the outage is spent.
func (s *GateControl) reviewOutage(ctx context.Context, p config.Project, run model.Run, head, detail string,
	cause error) error {
	due, spent := s.host.agentOutage(ctx, p, run, head, cause)
	if err := s.reviewEnd(ctx, p, run, model.EventReviewFailed, detail, due, reviewResult{}); err != nil {
		return err
	}
	if spent == "" {
		return nil
	}
	return s.host.askOwnerErr(ctx, p, run, model.StopGate, cause, spent)
}

// verifyOutage is reviewOutage for a verify.
func (s *Scheduler) verifyOutage(ctx context.Context, p config.Project, run model.Run, head string,
	cause error) error {
	due, spent := s.agentOutage(ctx, p, run, head, cause)
	if spent != "" {
		return s.askOwnerErr(ctx, p, run, model.StopGate, cause, spent)
	}
	return s.armRegate(ctx, p, run.TaskID, due)
}

// endIdleOutage ends the outage of task id after a successful catch-up with no run of kind behind it; failed is the
// error of the step behind the catch-up, returned as it is.
func (s *Scheduler) endIdleOutage(ctx context.Context, id model.TaskID, kind model.LeaseKind, tidied bool,
	failed error) error {
	if !tidied || failed != nil {
		return failed
	}
	running, err := s.hasLease(ctx, id, kind)
	if err == nil && !running {
		delete(s.agentDown, id)
	}
	return err
}

// endGreenOutage ends the outage of task id on a green gate read: no review or verify is due any more.
func (s *Scheduler) endGreenOutage(id model.TaskID, step gate.Step) {
	if step.Err == nil && step.Result.Verdict.IsGreen() {
		delete(s.agentDown, id)
	}
}

// catchUpFailed waits out a forge outage of the catch-up before a review or verify, and asks the owner otherwise.
func (s *Scheduler) catchUpFailed(ctx context.Context, p config.Project, run model.Run, ref, head string,
	err error) error {
	detail := HygieneFailedDetail + ref + ": " + err.Error()
	if forgeOutage(err) {
		due, spent := s.agentOutage(ctx, p, run, head, err)
		if spent == "" {
			return s.armRegate(ctx, p, run.TaskID, due)
		}
		detail = spent
	} else {
		delete(s.agentDown, run.TaskID)
	}
	return s.askOwnerErr(ctx, p, run, model.StopGate, err, detail)
}
