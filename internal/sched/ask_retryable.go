package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// askOwnerErr is askOwner for a failed read: the question is retryable when err is transient (forge.Transient).
func (s *Scheduler) askOwnerErr(ctx context.Context, p config.Project, run model.Run, err error, detail string) error {
	return s.askOwnerRetry(ctx, p, run, forge.Transient(err), fixedDetail(detail))
}

// askOwnerRetry is askOwnerWith whose question says whether a retry can help (OA-25).
func (s *Scheduler) askOwnerRetry(ctx context.Context, p config.Project, run model.Run, retryable bool,
	build detailTx) error {
	var attrs model.Attrs
	if retryable {
		attrs = model.Attrs{model.AttrRetryable: model.AttrTrue}
	}
	return s.askOwnerAttrs(ctx, p, run, attrs, build)
}

// askOwnerAttrs is askOwnerWith whose task_state carries attrs (OA-25, GH-53).
func (s *Scheduler) askOwnerAttrs(ctx context.Context, p config.Project, run model.Run, attrs model.Attrs,
	build detailTx) error {
	detail, err := s.toOwnerWith(ctx, p, run, model.TaskNeedsOwner, attrs, build)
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
