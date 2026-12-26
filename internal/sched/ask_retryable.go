package sched

import (
	"context"
	"errors"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// ReadCancelledLog is logged when a forge read cancelled by shutdown asks the owner nothing (SCENARIOS GH-55).
const ReadCancelledLog = "sched: forge read cancelled, no question asked"

// askOwnerErr is askOwner for a failed read: its cause is transient when err is (forge.Transient), else cause; a
// read cancelled by shutdown asks nothing.
func (s *Scheduler) askOwnerErr(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, err error,
	detail string) error {
	if s.readCancelled(ctx, p, run, err) {
		return nil
	}
	// The gate's spent rate limit resets still ask once (GH-94).
	if !errors.Is(err, gate.ErrUnreachable) {
		if deferred, derr := s.deferAsk(ctx, p, run, err); deferred {
			return derr
		}
	}
	if forge.Transient(err) {
		cause = model.StopTransient
	}
	return s.askOwner(ctx, p, run, cause, detail)
}

// readCancelled reports a read cut off by shutdown (a cancelled context, or a call killed while fanind drains),
// which says nothing about the forge: the gate reads again after the restart.
func (s *Scheduler) readCancelled(ctx context.Context, p config.Project, run model.Run, err error) bool {
	killedInDrain := s.d.Drain.On() && forge.Transient(err)
	if ctx.Err() == nil && !errors.Is(err, context.Canceled) && !killedInDrain {
		return false
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, ReadCancelledLog, "err", err)
	return true
}

// askOwnerAttrs is askOwnerWith whose task_state carries attrs (OA-25, GH-53).
func (s *Scheduler) askOwnerAttrs(ctx context.Context, p config.Project, run model.Run, cause model.StopCause,
	attrs model.Attrs, build detailTx) error {
	detail, err := s.toOwnerWith(ctx, p, run, model.TaskNeedsOwner, cause, attrs, build)
	if err != nil {
		return err
	}
	if s.d.Owner != nil {
		return nil
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	note := notify.Note{Project: p.Name, TaskID: run.TaskID, Text: detail, Priority: notify.PriorityHigh,
		Key: notify.TaskKey(run.TaskID), State: notify.StateNeedsOwner}
	s.goCounted(ctx, log, func(ctx context.Context) { s.note(ctx, log, run, note) })
	return nil
}
