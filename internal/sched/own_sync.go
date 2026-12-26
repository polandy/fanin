package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	// SyncGrace is how long the PR may still answer the old head after the forge accepted a branch update; a head
	// unchanged after it is an update without effect (SCENARIOS MG-37).
	SyncGrace = 2 * time.Minute
	// syncReread is the wait between two reads of the head within SyncGrace.
	syncReread = 20 * time.Second
)

// ownSync is a base sync the forge accepted: the head it was requested for and when. lapsed marks one whose head was
// still unchanged after SyncGrace, which is counted and may be sent again.
type ownSync struct {
	head   string
	at     time.Time
	lapsed bool
}

// syncRead is what a gate turn read about the remembered sync, off the loop.
type syncRead struct {
	sync ownSync
	// head is the PR's head, "" when the turn read none or the PR is not open.
	head string
	// own is true when head only adds merge commits to the sync's head; unread marks a comparison that failed.
	own, unread bool
}

// readSync compares the head a gate turn read with the head of the remembered sync.
func (s *Scheduler) readSync(ctx context.Context, p config.Project, run model.Run, sync ownSync, tap *ciTap) syncRead {
	r := syncRead{sync: sync}
	if sync.head == "" || !tap.ok || tap.pr.State != forge.StateOpen {
		return r
	}
	if r.head = tap.pr.HeadSHA; r.head != "" && r.head != sync.head {
		own, err := s.onlyMerges(ctx, p, run, sync.head, r.head)
		if err != nil {
			s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: new head not compared with the base sync; "+
				"not counted yet", "from", sync.head, "head", r.head, "err", err)
		}
		r.own, r.unread = own, err != nil
	}
	return r
}

// settleSync judges the task's remembered sync by the head its gate turn read (SCENARIOS MG-37): an unchanged head is
// read again within SyncGrace and counts after it, a changed one counts unless it is only fanind's sync. final
// marks a turn with a verdict, done that its step is not to be applied.
func (s *Scheduler) settleSync(ctx context.Context, p config.Project, run model.Run, pr int, r syncRead,
	final bool) (done bool, err error) {
	id := run.TaskID
	if sync, ok := s.syncs[id]; !ok || sync != r.sync || r.head == "" {
		return false, nil
	}
	stale, err := s.staleGate(ctx, run)
	if err != nil {
		return false, err
	}
	switch {
	case stale || r.unread:
		return false, nil
	case r.head != r.sync.head:
		delete(s.syncs, id)
		if r.own {
			return false, nil
		}
		return s.countMove(ctx, p, run, pr)
	case r.sync.lapsed || !final:
		return false, nil
	case s.d.Clock.Now().Before(r.sync.at.Add(SyncGrace)):
		return true, s.awaitSync(ctx, p, run, r.sync)
	}
	r.sync.lapsed = true
	s.syncs[id] = r.sync
	return s.countMove(ctx, p, run, pr)
}

// awaitSync remembers sync and reads the gate again after syncReread, at the latest when SyncGrace ends.
func (s *Scheduler) awaitSync(ctx context.Context, p config.Project, run model.Run, sync ownSync) error {
	id := run.TaskID
	s.syncs[id] = sync
	s.gates[id] = gate.State{}
	due := s.d.Clock.Now().Add(syncReread)
	if end := sync.at.Add(SyncGrace); end.Before(due) {
		due = end
	}
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: id, Kind: gate.TimerRetry, DueAt: due})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: wait for the base sync of %s: %w", id, err)
	}
	return nil
}

// syncPending waits for the base sync a merge left; a covered go stands for the gate of the new head (MG-43, MG-53).
func (s *Scheduler) syncPending(ctx context.Context, j mergeJob, end mergeEnd) error {
	s.madeMerge(j.run.TaskID, end.made)
	if err := s.standGo(ctx, j, unmergedEarlyGo); err != nil {
		return err
	}
	return s.awaitSync(ctx, j.p, j.run, *end.sync)
}

// syncEnd ends a merge whose branch update the forge accepted, or refused because the head had moved: a head that
// still answers head waits for sync, without one it counts as a move.
func (s *Scheduler) syncEnd(ctx context.Context, j mergeJob, head string, sync ownSync) mergeEnd {
	wait := mergeEnd{moved: true}
	if sync.head != "" {
		wait = mergeEnd{sync: &sync}
	}
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	cur, err := s.openHead(ctx, j)
	if err != nil {
		log.WarnContext(ctx, "sched: head unreadable after a base sync", "pr", j.ref(), "err", err)
		return wait
	}
	if cur == "" || cur == head {
		return wait
	}
	own, err := s.onlyMerges(ctx, j.p, j.run, head, cur)
	if err != nil {
		log.WarnContext(ctx, "sched: new head not compared with the base sync", "from", head, "head", cur, "err", err)
		return wait
	}
	return mergeEnd{moved: true, own: own}
}

// syncMoved reports whether the head that a re-gate found moved is only the base sync remembered for the go's head.
func (s *Scheduler) syncMoved(ctx context.Context, j mergeJob) bool {
	return j.sync.head != "" && j.sync.head == j.goHead && s.baseMergedHead(ctx, j, j.goHead) != ""
}
