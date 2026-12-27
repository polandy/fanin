package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// BaseWatchEvery is how often a project reads its base head for a red no merge has seen (SCENARIOS MG-24).
const BaseWatchEvery = 5 * time.Minute

// BaseWatchHolder holds the project lock while the base watch reads the base and opens a hold.
const BaseWatchHolder = "base-watch"

// The log lines of the base watch (SCENARIOS MG-24 to MG-26).
const (
	// BaseWatchReadLog is logged at debug level for each base head the watch read and judged.
	BaseWatchReadLog = "sched: base watch read the base head"
	// BaseWatchDoneLog is logged at debug level on the loop when a base watch ended.
	BaseWatchDoneLog = "sched: base watch done"
	// BaseWatchHeldLog is logged at debug level when a standing ci hold spares the read.
	BaseWatchHeldLog = "sched: base watch skips the read, a ci hold stands"
	// BaseWatchLockedLog is logged at debug level when a merge holds the project lock; it reads the base itself.
	BaseWatchLockedLog = "sched: base watch skips the read, the project lock is held"
	// BaseWatchOpenedLog is logged when the watch opened the ci hold of a red base head.
	BaseWatchOpenedLog = "sched: base watch opened the ci hold of a red base head"
	// BaseWatchPendingLog is logged when the red head's run has not concluded; the next watch reads its log (GH-61).
	BaseWatchPendingLog = "sched: base watch: the failed run has not concluded; no ci hold until its log is readable"
	// BaseWatchUnreadLog is logged when the watch cannot read the base or look for its fix; no hold opens.
	BaseWatchUnreadLog = "sched: base watch cannot read the base branch; no ci hold"
)

// armBaseWatch arms the base watch timer of project when it has none and BaseCI is set (SCENARIOS MG-24).
func (s *Scheduler) armBaseWatch(ctx context.Context, project string) error {
	if s.d.BaseCI == nil {
		return nil
	}
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the armed timers: %w", err)
	}
	for _, t := range armed {
		if t.Project == project && t.Kind == TimerBaseWatch {
			return nil
		}
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: project, Kind: TimerBaseWatch,
			DueAt: s.d.Clock.Now().Add(BaseWatchEvery)})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: arm the base watch of %s: %w", project, err)
	}
	return nil
}

// firerOf is the handler of a due timer of kind: the ci hold, the base watch, the auto resume and the forge outage
// poll have their own.
func (s *Scheduler) firerOf(kind string) func(context.Context, config.Project, store.Timer) error {
	switch kind {
	case TimerCIHold:
		return s.fireCIHold
	case TimerBaseWatch:
		return s.fireBaseWatch
	case TimerReleaseHold:
		return s.fireReleaseHold
	case TimerBotHold:
		return s.fireBotHold
	case TimerAutoResume:
		return s.fireAutoResume
	case TimerForgeOutage:
		return s.fireForgeOutage
	case TimerSpawnRetry:
		return s.fireSpawnRetry
	case TimerQuotaResume:
		return s.fireQuotaResume
	case TimerStateBudget:
		return s.fireStateBudget
	}
	return s.fire
}

// fireBaseWatch re-arms the base watch and reads the base off the loop; one read per project at a time.
func (s *Scheduler) fireBaseWatch(ctx context.Context, p config.Project, t store.Timer) error {
	if err := s.rearm(ctx, t, s.d.Clock.Now().Add(BaseWatchEvery), nil); err != nil {
		return err
	}
	if s.d.BaseCI == nil || s.baseReading[p.Name] {
		return nil
	}
	s.baseReading[p.Name] = true
	log := s.logFor(p.Name, "", "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		readErr, err := s.watchBase(ctx, p)
		s.post(ctx, func(ctx context.Context) {
			delete(s.baseReading, p.Name)
			defer log.DebugContext(ctx, BaseWatchDoneLog)
			switch {
			case err != nil:
				s.failWith(ctx, log, fmt.Errorf("sched: base watch of %s: %w", p.Name, err))
			case errors.Is(readErr, forge.ErrRunPending):
				log.InfoContext(ctx, BaseWatchPendingLog, "err", readErr)
			case readErr != nil:
				s.baseUnreadable(ctx, p, readErr)
			default:
				delete(s.baseUnread, p.Name)
			}
		})
	})
	return nil
}

// watchBase opens the ci hold of a red base head under the project lock: not while a ci hold stands, for a head
// whose hold was lifted, or for a red on merge.head_only_checks alone (SCENARIOS MG-24, MG-25).
func (s *Scheduler) watchBase(ctx context.Context, p config.Project) (readErr, err error) {
	log := s.logFor(p.Name, "", "")
	req := store.LockRequest{Project: p.Name, Holder: BaseWatchHolder, Lease: p.Merge.LockLease.Std()}
	err = s.d.Store.AcquireLock(ctx, req)
	if errors.Is(err, store.ErrLockHeld) {
		log.DebugContext(ctx, BaseWatchLockedLog, "err", err)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take the project lock of %s: %w", p.Name, err)
	}
	defer func() {
		if err := s.d.Store.ReleaseLock(ctx, p.Name, req.Holder); err != nil && ctx.Err() == nil {
			log.WarnContext(ctx, "sched: base watch lock not released; it frees when the lease ends", "err", err)
		}
	}()
	h, held, err := s.activeCIHold(ctx, p.Name, "")
	if err != nil {
		return nil, err
	}
	if held {
		log.DebugContext(ctx, BaseWatchHeldLog, "hold", h.ID)
		return nil, nil
	}
	head, readErr := s.d.BaseCI.BaseChecks(ctx, p)
	if readErr != nil {
		return readErr, nil
	}
	verdict, red := baseVerdict(head.Checks)
	log.DebugContext(ctx, BaseWatchReadLog, "sha", head.SHA, "red", red, "verdict", verdict)
	if verdict != ciRed || onlyHeadChecks(p, red) {
		return nil, nil
	}
	lookErr, err := s.openCIHold(ctx, p, log, head, red)
	if err != nil || lookErr != nil {
		return lookErr, err
	}
	if h, held, err = s.activeCIHold(ctx, p.Name, ""); err == nil && held {
		log.InfoContext(ctx, BaseWatchOpenedLog, "hold", h.ID, "sha", head.SHA, "fix", h.FixTask)
	}
	return nil, err
}

// baseUnreadable logs a failed base watch and notes the owner once until a read succeeds (SCENARIOS MG-26).
func (s *Scheduler) baseUnreadable(ctx context.Context, p config.Project, err error) {
	log := s.logFor(p.Name, "", "")
	log.WarnContext(ctx, BaseWatchUnreadLog, "err", err)
	if s.baseUnread[p.Name] {
		return
	}
	s.baseUnread[p.Name] = true
	note := notify.Note{Project: p.Name, Text: fmt.Sprintf("base watch of %s: CI of %s unreadable: %v; no merge stop "+
		"opens until a read succeeds, 'fanin hold add ci' opens one by hand", p.Name, p.Base, err)}
	s.goCounted(ctx, log, func(ctx context.Context) { s.note(ctx, log, model.Run{}, note) })
}
