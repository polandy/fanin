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

// The values of model.AttrCutMerge: whose merge a rate limit kept from being confirmed.
const (
	cutOwnMerge     = "own"
	cutOutsideMerge = "outside"
)

// gateAnew ends merge j and takes a normal gate turn. A rate-limited merge a restart cut off keeps only a go bound to
// a head and is noted, so finding its PR merged still runs the hook (SCENARIOS GH-107).
func (s *MergeQueue) gateAnew(ctx context.Context, j mergeJob, limited bool) error {
	id := j.run.TaskID
	cut := limited && j.resume == resumeMerge
	if cut {
		if err := s.noteCutMerge(ctx, j); err != nil {
			return err
		}
	}
	s.goAgain[id] = !cut || j.goHead != ""
	return s.host.gateTurn(ctx, j.p, j.run, j.pr)
}

func (s *MergeQueue) noteCutMerge(ctx context.Context, j mergeJob) error {
	whose := cutOwnMerge
	if j.outside {
		whose = cutOutsideMerge
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventForgeRateLimited, Project: j.p.Name,
			TaskID: j.run.TaskID, RunID: j.run.ID, Detail: "forge rate limited: merge of " + j.ref() + " unconfirmed",
			Attrs: model.Attrs{model.AttrPR: strconv.Itoa(j.pr), model.AttrCutMerge: whose}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: note the cut-off merge of %s: %w", j.run.TaskID, err)
	}
	return nil
}

// cutMerge is the job that ends the cut-off merge of PR pr through the merge path, nil when none was noted.
func (s *MergeQueue) cutMerge(ctx context.Context, p config.Project, run model.Run, pr int) (*mergeJob, error) {
	events, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventForgeRateLimited)
	if err != nil {
		return nil, fmt.Errorf("sched: read the cut-off merge of %s: %w", run.TaskID, err)
	}
	for _, ev := range events {
		whose := ev.Attrs[model.AttrCutMerge]
		if whose == "" || ev.Attrs[model.AttrPR] != strconv.Itoa(pr) {
			continue
		}
		task, err := s.d.Store.Task(ctx, run.TaskID)
		if err != nil {
			return nil, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
		}
		return &mergeJob{p: p, run: run, pr: pr, shape: task.Shape, resume: resumeMerge,
			outside: whose == cutOutsideMerge}, nil
	}
	return nil, nil
}

// endCutMerge runs j unless a merge of its task is already on its way.
func (s *MergeQueue) endCutMerge(ctx context.Context, j mergeJob) error {
	merging, err := s.host.hasLease(ctx, j.run.TaskID, model.LeaseMerge)
	if err != nil || merging || s.host.waiting(j.run.TaskID, model.LeaseMerge) {
		return err
	}
	return s.beginMerge(ctx, j)
}

// closedAnalysis settles an analysis task whose PR is closed: a cut-off merge of it is looked up first.
func (s *GateControl) closedAnalysis(ctx context.Context, p config.Project, run model.Run, pr int, why string) error {
	j, err := s.host.cutMerge(ctx, p, run, pr)
	if err != nil {
		return err
	}
	if j == nil {
		return s.host.blockAnalysis(ctx, p, run, model.StopOther, why)
	}
	return s.host.closedPR(ctx, p, run, pr, why)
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

// gateOwed posts a widened scope a rate limit deferred ahead of the gate read, else reads the gate.
func (s *Scheduler) gateOwed(ctx context.Context, p config.Project, run model.Run, pr int) error {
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
