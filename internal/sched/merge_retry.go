package sched

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// RetryBackoff is the wait before the first retry of a pre-go check or merge; each later one waits twice as long
// (SCENARIOS MG-22, RP-27).
const RetryBackoff = time.Minute

// resumeKind is the part of a merge a restart or a retry starts again.
type resumeKind int

const (
	_ resumeKind = iota // no restart cut the merge off
	// resumeMerge reads the forge first: the merge may have landed before the stop.
	resumeMerge
	// resumeHook runs only the hook of a recorded merge.
	resumeHook
	// resumeRecord records a merge the forge made but the store did not take (SCENARIOS RP-27).
	resumeRecord
)

// retryKind is how a merge that ended in a store error starts again.
type retryKind int

const (
	_ retryKind = iota // not set: an error before the forge merge, which runs the whole merge again
	// retryRecord only records the merge the forge already made; Merge is never called again.
	retryRecord
	// retryNone is not retried: the merge is recorded and the error came after.
	retryNone
)

// retryKey is one step of a task that retries: its pre-go check or its merge.
type retryKey struct {
	id   model.TaskID
	kind model.LeaseKind
}

// retryState counts the retries of each step and marks the ones waiting out their backoff.
type retryState struct {
	attempts map[retryKey]int
	// pending is the sequence of the backoff a step waits out; a fire with another sequence is stale.
	pending map[retryKey]uint64
	seq     uint64
}

// waiting reports whether the step kind of task id waits out a retry backoff.
func (s *Scheduler) waiting(id model.TaskID, kind model.LeaseKind) bool {
	_, ok := s.retries.pending[retryKey{id, kind}]
	return ok
}

// retryDone forgets the retries of the step kind of task id: it ended with a result.
func (s *Scheduler) retryDone(id model.TaskID, kind model.LeaseKind) {
	delete(s.retries.attempts, retryKey{id, kind})
}

// retryStep starts the step kind of run again after the backoff of its next attempt, recorded as a merge_retried
// event; once the attempts of p are spent, exhausted runs instead (SCENARIOS MG-22, RP-27).
func (s *Scheduler) retryStep(ctx context.Context, p config.Project, run model.Run, kind model.LeaseKind,
	reason model.MergeRetryReason, why string, again, exhausted func(context.Context) error) error {
	if s.retries.attempts == nil {
		s.retries.attempts, s.retries.pending = map[retryKey]int{}, map[retryKey]uint64{}
	}
	k := retryKey{run.TaskID, kind}
	n := s.retries.attempts[k] + 1
	if n > p.Merge.RetryAttempts {
		delete(s.retries.attempts, k)
		return exhausted(ctx)
	}
	s.retries.attempts[k] = n
	wait := RetryBackoff << (n - 1)
	wake := s.d.Clock.After(wait)
	s.retries.seq++
	seq := s.retries.seq
	s.retries.pending[k] = seq
	detail := fmt.Sprintf("%s retry %d of %d in %s: %s", kind, n, p.Merge.RetryAttempts, wait, why)
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMergeRetried, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: detail, Attrs: model.Attrs{model.AttrAttempt: strconv.Itoa(n),
				model.AttrReason: string(reason)}})
		return err
	})
	if err != nil {
		delete(s.retries.pending, k)
		return fmt.Errorf("sched: record the %s retry of %s: %w", kind, run.TaskID, err)
	}
	s.d.Stats.MergeRetry(string(reason))
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.WarnContext(ctx, "sched: "+detail)
	s.goCounted(ctx, log, func(ctx context.Context) {
		select {
		case <-wake:
		case <-ctx.Done():
			return
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.retries.pending[k] != seq {
				return
			}
			delete(s.retries.pending, k)
			if s.gone(ctx, run.TaskID) {
				return
			}
			if err := again(ctx); err != nil {
				s.fail(ctx, fmt.Errorf("sched: retry the %s of %s: %w", kind, run.TaskID, err))
			}
		})
	})
	return nil
}

// gatingRun reports whether run is still the latest run of its gating task, so a retry of its step applies.
func (s *Scheduler) gatingRun(ctx context.Context, run model.Run) (bool, error) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s for a retry: %w", run.TaskID, err)
	}
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s for a retry: %w", run.TaskID, err)
	}
	return task.State == model.TaskGating && len(runs) > 0 && runs[len(runs)-1].ID == run.ID, nil
}

// mergeExpired retries a merge whose lease expired, reading the PR first; a task no longer gating, as one whose
// merge is recorded, or a merge whose attempts are spent asks the owner (SCENARIOS WD-9, MG-22).
func (s *Scheduler) mergeExpired(ctx context.Context, j mergeJob) error {
	ask := func(ctx context.Context) error {
		return s.askLive(ctx, j.p, j.run, MergeErrorDetail+j.ref()+": "+ErrLeaseExpired.Error())
	}
	live, err := s.gatingRun(ctx, j.run)
	if err != nil {
		return err
	}
	if !live {
		return ask(ctx)
	}
	return s.retryStep(ctx, j.p, j.run, model.LeaseMerge, model.RetryMergeLease, ErrLeaseExpired.Error(),
		func(ctx context.Context) error {
			j.resume = resumeMerge
			return s.mergeAgain(ctx, j)
		}, ask)
}

// mergeStoreError retries a merge that ended in a store error: the whole merge before the forge merged, only the
// record after; once the attempts are spent the error stands (SCENARIOS RP-27).
func (s *Scheduler) mergeStoreError(ctx context.Context, j mergeJob, end mergeEnd) error {
	if end.retry == retryRecord {
		j.resume = resumeRecord
	}
	return s.retryStep(ctx, j.p, j.run, model.LeaseMerge, model.RetryStoreError, end.err.Error(),
		func(ctx context.Context) error { return s.mergeAgain(ctx, j) },
		func(context.Context) error { return end.err })
}

// mergeAgain begins the retry j of a merge whose task still gates on the same run.
func (s *Scheduler) mergeAgain(ctx context.Context, j mergeJob) error {
	live, err := s.gatingRun(ctx, j.run)
	if err != nil || !live {
		return err
	}
	return s.beginMerge(ctx, j)
}

// recordAgain records a merge the forge made on an earlier attempt; it never merges again (SCENARIOS RP-27).
func (s *Scheduler) recordAgain(ctx context.Context, j mergeJob) mergeEnd {
	fixFor, err := s.ciHoldFixedBy(ctx, j)
	if err != nil {
		return mergeEnd{err: err, retry: retryRecord}
	}
	return s.afterMerge(ctx, j, fixFor)
}

// preGoExpired runs a pre-go check whose lease expired again while its run still gates; once the attempts are spent
// it asks the owner (SCENARIOS WD-9, MG-22).
func (s *Scheduler) preGoExpired(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error {
	ref := "#" + strconv.Itoa(v.PR)
	return s.retryStep(ctx, p, run, model.LeasePreGo, model.RetryPreGoLease, ErrLeaseExpired.Error(),
		func(ctx context.Context) error {
			live, err := s.gatingRun(ctx, run)
			if err != nil || !live {
				return err
			}
			return s.ready(ctx, p, run, v)
		},
		func(ctx context.Context) error {
			return s.askLive(ctx, p, run, PreGoFailedDetail+ref+": "+ErrLeaseExpired.Error())
		})
}
