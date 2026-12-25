package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// deferForge defers a gate step that failed on a forge rate limit until the reset, without a question. It reports
// false for any other error, and for a task the step cannot be started again for (SCENARIOS GH-35, GH-106).
func (s *Scheduler) deferForge(ctx context.Context, p config.Project, run model.Run, ref string,
	err error) (bool, error) {
	until, ok := forge.RateLimitUntil(err)
	if !ok {
		return false, nil
	}
	kind, ok, kerr := s.forgeRetryKind(ctx, run)
	if kerr != nil {
		return true, kerr
	}
	if !ok {
		return false, nil
	}
	if now := s.d.Clock.Now(); !until.After(now) {
		until = now.Add(forge.RateLimitDefaultWait)
	}
	detail := fmt.Sprintf("forge rate limited until %s: %s waits", until.UTC().Format(forge.RateLimitClockFormat), ref)
	if err := s.startRateHold(ctx, p, run, until); err != nil {
		return true, err
	}
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: forge rate limited, gate step deferred", "pr", ref,
		"until", until)
	return true, s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventForgeRateLimited, Project: p.Name,
			TaskID: run.TaskID, RunID: run.ID, Detail: detail}); err != nil {
			return err
		}
		if kind == "" {
			return nil
		}
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: kind,
			DueAt: until.Add(gate.RateLimitMargin)})
		return err
	})
}

// forgeRetryKind is the timer that starts a deferred step of run again, "" when the next report reads the forge
// anyway; ok is false when the task's state has no such step.
func (s *Scheduler) forgeRetryKind(ctx context.Context, run model.Run) (kind string, ok bool, err error) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return "", false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State == model.TaskGating {
		return gate.TimerRetry, true, nil
	}
	if task.State != model.TaskRunning {
		return "", false, nil
	}
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return "", false, fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	if cur.State != model.RunReported {
		return "", true, nil
	}
	if res := cur.Result; res != nil && (res.Kind == model.ResultDonePR || res.Kind == model.ResultBlocked) {
		return TimerHeadRetry, true, nil
	}
	return "", false, nil
}

// deferAsk is deferForge for a step about to ask the owner, naming the PR the task holds.
func (s *Scheduler) deferAsk(ctx context.Context, p config.Project, run model.Run, err error) (bool, error) {
	if _, ok := forge.RateLimitUntil(err); !ok {
		return false, nil
	}
	task, terr := s.d.Store.Task(ctx, run.TaskID)
	if terr != nil {
		return true, fmt.Errorf("sched: read task %s: %w", run.TaskID, terr)
	}
	return s.deferForge(ctx, p, run, "#"+strconv.Itoa(reportedPROf(task, run)), err)
}

// weighDeferred weighs a blocked report whose forge read a rate limit deferred; false when none did.
func (s *GateControl) weighDeferred(ctx context.Context, p config.Project, task model.Task, run model.Run) (bool, error) {
	if run.State != model.RunReported || run.Result == nil || run.Result.Kind != model.ResultBlocked {
		return false, nil
	}
	limited, err := s.lastSeq(ctx, task.ID, model.EventForgeRateLimited)
	if err != nil || limited == 0 {
		return err != nil, err
	}
	reported, err := s.lastSeq(ctx, task.ID, model.EventResultReported)
	if err != nil || reported > limited {
		return err != nil, err
	}
	res := *run.Result
	if took, err := s.host.scopeBlocked(ctx, p, task, run, res); took || err != nil {
		return true, err
	}
	return true, s.host.blockAnalysis(ctx, p, run, blockedCause(res.Reason), res.Text)
}

// oweResume keeps a resumed merge whose PR a rate limit kept from being read: the PR may be merged already, which
// no gate read turns green.
func (s *MergeQueue) oweResume(j mergeJob, end mergeEnd) {
	if !end.resume {
		return
	}
	j.lease, j.owed = store.Lease{}, true
	s.resumeOwed[j.run.TaskID] = j
}

// forgetPending drops what was kept for a later merge of task id, now that one begins.
func (s *MergeQueue) forgetPending(id model.TaskID) {
	delete(s.host.heldMerges(), id)
	delete(s.mergeErr, id)
	s.dropStanding(id)
}

// dropStanding drops the standing go of task id and the resumed merge owed on it: without that go nothing may start
// the merge again, after a restart either (SCENARIOS GH-107).
func (s *MergeQueue) dropStanding(id model.TaskID) {
	delete(s.goAgain, id)
	delete(s.resumeOwed, id)
}

// merging reports whether a merge of task id is in flight, waits for its retry or is owed after a rate limit; the
// stored phase then stays merging, so a restart runs the merge again (SCENARIOS GH-107).
func (s *Scheduler) merging(id model.TaskID) bool {
	_, owed := s.resumeOwed[id]
	return owed || s.inFlight(id, model.LeaseMerge) || s.waiting(id, model.LeaseMerge)
}

// gateLeftScope gates the PR of a run whose outside files the owner left as is, since a rate limit kept that gate
// from starting; weighing the scope again would ask a second time (SCENARIOS SC-6). False for any other run.
func (s *Scheduler) gateLeftScope(ctx context.Context, p config.Project, run model.Run) (bool, error) {
	if run.State != model.RunReported || run.Result == nil || run.Result.Kind != model.ResultDonePR {
		return false, nil
	}
	q, ok, err := s.pendingScopeAnswer(ctx, run)
	if err != nil || !ok || q.Answer == model.ScopeWiden {
		return false, err
	}
	return true, s.gateScopeRed(ctx, p, run, run.Result.PR, q.Head)
}

// lastSeq is the sequence number of the task's newest event of type typ, 0 without one.
func (s *GateControl) lastSeq(ctx context.Context, id model.TaskID, typ model.EventType) (int64, error) {
	ev, err := s.d.Store.LastTaskEvent(ctx, id, typ)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("sched: read the last %s event of %s: %w", typ, id, err)
	}
	return ev.Seq, nil
}

// gateOwed runs what a rate limit deferred ahead of the gate read (a resumed merge, a widened scope's post), else
// reads the gate.
func (s *Scheduler) gateOwed(ctx context.Context, p config.Project, run model.Run, pr int) error {
	if j, ok := s.resumeOwed[run.TaskID]; ok {
		j.p = p // the config may have been reloaded during the wait
		return s.beginMerge(ctx, j)
	}
	if s.scopeOwed[run.TaskID] {
		return s.repostScope(ctx, p, run.TaskID)
	}
	return s.gateTurn(ctx, p, run, pr)
}

// repostFailed defers a repost that hit a rate limit and owes the post to the next gate read, else asks.
func (s *Scheduler) repostFailed(ctx context.Context, p config.Project, run model.Run, ref string, err error,
	detail string) error {
	deferred, derr := s.deferForge(ctx, p, run, ref, err)
	if deferred {
		s.scopeOwed[run.TaskID] = true
		return derr
	}
	return s.askOwnerErr(ctx, p, run, model.StopGate, err, detail)
}
