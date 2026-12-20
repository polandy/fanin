package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/triage"
)

// LeaseSlack is added to an activity's own time limit to form its lease term; a gate read has no limit of its own
// and gets LeaseSlack alone (SCENARIOS WD-9).
const LeaseSlack = 10 * time.Minute

// The lines the leases of background work leave (SCENARIOS WD-9).
const (
	// ReconcileLeaseExpired leads the reason of a reconciled event that ended an expired lease; the kind follows.
	ReconcileLeaseExpired = "activity lease expired: "
	// LeaseExpiredLog is logged when an activity ran past its lease and is restarted or reported.
	LeaseExpiredLog = "sched: background work ran past its lease, restarted or reported"
	// LeaseStaleLog is logged when an activity returns after its lease ended; its result is dropped.
	LeaseStaleLog = "sched: background work returned after its lease ended, result dropped"
)

// ErrLeaseExpired is the cause an activity that ran past its lease is reported with.
var ErrLeaseExpired = errors.New("sched: background work ran past its lease")

// leased is a background activity of this process in flight under a store lease.
type leased struct {
	lease  store.Lease
	cancel context.CancelFunc
	// expired restarts or reports the activity once its lease ran out; nil only ends the lease.
	expired func(context.Context) error
}

// leaseTerm is how long an activity of kind may run in project p before the reconciler takes it as stuck.
func leaseTerm(p config.Project, kind model.LeaseKind) time.Duration {
	var own time.Duration
	switch kind {
	case model.LeaseGate:
	case model.LeaseReview:
		own = cmp.Or(p.ReviewTimeout.Std(), review.DefaultOCTimeout)
	case model.LeaseVerify:
		if p.VerifyRun != nil {
			own = p.VerifyRun.Timeout.Std()
		}
	case model.LeasePreGo:
		own = cmp.Or(p.PreGoCheckTimeout.Std(), hook.PreGoTimeout)
	case model.LeasePick:
		own = pick.DefaultTimeout
	case model.LeasePlan:
		own = plan.DefaultTimeout
	case model.LeaseTriage:
		own = triage.DefaultTimeout
	case model.LeaseMerge:
		own = p.Merge.LockWait.Std() + cmp.Or(p.PostMergeHookTimeout.Std(), hook.DefaultTimeout)
	}
	return own + LeaseSlack
}

// takeLease stores the lease of an activity of task id and returns it with the ctx the activity runs under; the
// ctx ends when the lease ends or expires.
func (s *Reconciler) takeLease(ctx context.Context, p config.Project, id model.TaskID, kind model.LeaseKind,
	subject string, expired func(context.Context) error) (store.Lease, context.Context, error) {
	return s.takeLeaseAt(ctx, p, id, kind, subject, "", expired)
}

// takeLeaseAt is takeLease for an activity that leaves its result in the file result, read at the next start.
func (s *Reconciler) takeLeaseAt(ctx context.Context, p config.Project, id model.TaskID, kind model.LeaseKind,
	subject, result string, expired func(context.Context) error) (store.Lease, context.Context, error) {
	if !kind.GoesOnInDrain() || s.host.stopping() {
		if err := s.host.refuseInDrain(ctx, p, id, string(kind), subject); err != nil {
			return store.Lease{}, nil, fmt.Errorf("sched: take the %s lease of task %s: %w", kind, id, err)
		}
	}
	l, err := s.d.Store.TakeLease(ctx, store.LeaseRequest{Project: p.Name, TaskID: id, Kind: kind, Subject: subject,
		Result: result, Term: leaseTerm(p, kind)})
	if err != nil {
		return store.Lease{}, nil, fmt.Errorf("sched: take the %s lease of task %s: %w", kind, id, err)
	}
	actx, cancel := context.WithCancel(ctx)
	s.inflight[l.Token] = leased{lease: l, cancel: cancel, expired: expired}
	return l, actx, nil
}

// endLease ends the lease of an activity that returned; false means the lease ended before, or the store cannot
// say, and the result must not apply.
func (s *Reconciler) endLease(ctx context.Context, l store.Lease) bool {
	ended, err := s.d.Store.EndLease(ctx, l)
	if err != nil {
		s.host.fail(ctx, fmt.Errorf("sched: end the %s lease of task %s: %w", l.Kind, l.TaskID, err))
		return false
	}
	if a, ok := s.inflight[l.Token]; ok {
		a.cancel()
		delete(s.inflight, l.Token)
	}
	if !ended {
		s.host.logFor(l.Project, l.TaskID, "").WarnContext(ctx, LeaseStaleLog, "kind", l.Kind)
	}
	return ended
}

// inFlight reports whether this process runs an activity of kind for task id.
func (s *Reconciler) inFlight(id model.TaskID, kind model.LeaseKind) bool {
	for _, a := range s.inflight {
		if a.lease.TaskID == id && a.lease.Kind == kind {
			return true
		}
	}
	return false
}

// hasLease reports whether the store holds a lease of kind for task id; an unreadable store is an error.
func (s *Reconciler) hasLease(ctx context.Context, id model.TaskID, kind model.LeaseKind) (bool, error) {
	held, err := s.d.Store.HasLease(ctx, id, kind)
	if err != nil {
		return false, fmt.Errorf("sched: read the %s lease of task %s: %w", kind, id, err)
	}
	return held, nil
}

// expireLeases ends every expired lease of a scheduled project, each with a reconciled event, and restarts or
// reports the activity it covered (SCENARIOS WD-9).
func (s *Reconciler) expireLeases(ctx context.Context, leases []store.Lease) error {
	for token, a := range s.unreported {
		if err := s.reportExpired(ctx, a); err != nil {
			return err
		}
		delete(s.unreported, token)
	}
	now := s.d.Clock.Now()
	for _, l := range leases {
		p, ok := s.host.project(l.Project)
		if !ok || !l.Expired(now) {
			continue
		}
		var ended bool
		err := s.recordReconciled(ctx, p, l.TaskID, "", ReconcileLeaseExpired+string(l.Kind),
			func(ctx context.Context, tx *store.Tx) error {
				var err error
				ended, err = tx.EndLease(ctx, l)
				return err
			})
		if err != nil {
			return err
		}
		a, mine := s.inflight[l.Token]
		if !ended || !mine {
			continue
		}
		a.cancel()
		delete(s.inflight, l.Token)
		s.host.logFor(p.Name, l.TaskID, "").WarnContext(ctx, LeaseExpiredLog, "kind", l.Kind, "subject", l.Subject,
			"taken_at", l.TakenAt)
		if err := s.reportExpired(ctx, a); err != nil {
			s.unreported[l.Token] = a
			return err
		}
	}
	return nil
}

// reportExpired restarts or reports the activity a whose lease expired.
func (s *Reconciler) reportExpired(ctx context.Context, a leased) error {
	if a.expired == nil {
		return nil
	}
	if err := a.expired(ctx); err != nil {
		return fmt.Errorf("sched: report the expired %s lease of task %s: %w", a.lease.Kind, a.lease.TaskID, err)
	}
	return nil
}

// dropStaleLeases ends the leases a process before this one left: their activities died with it (SCENARIOS WD-9).
// It keeps the review and merge leases with a result file for resume to act on (SCENARIOS RP-21 to RP-25).
func (s *Reconciler) dropStaleLeases(ctx context.Context) error {
	ls, err := s.d.Store.Leases(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: read the leases of the process before: %w", err)
	}
	for _, l := range ls {
		if _, ok := s.host.project(l.Project); !ok || l.Result == "" {
			continue
		}
		switch l.Kind {
		case model.LeaseReview:
			s.cutReviews = append(s.cutReviews, l)
		case model.LeaseMerge:
			s.hookResults[l.TaskID] = l.Result
		}
	}
	for _, p := range s.host.projectList() {
		n, err := s.d.Store.DropLeases(ctx, p.Name)
		if err != nil {
			return fmt.Errorf("sched: resume: drop the leases of project %s: %w", p.Name, err)
		}
		if n > 0 {
			s.d.Log.InfoContext(ctx, "sched: resume: dropped the leases of the process before", "project", p.Name,
				"leases", n)
		}
	}
	return nil
}
