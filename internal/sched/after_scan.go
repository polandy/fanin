package sched

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// scan is what the silent-stop ladder read off the loop: the unpushed commits and whether the worktree is intact.
type scan struct {
	commits      []string
	err, treeErr error
}

// afterScan sends NUDGE_SECURE once while commits are unpushed or unknown, else resumes a routine stall once or asks
// the owner (AW-11, AW-12, AW-49, AW-60).
func (s *Scheduler) afterScan(ctx context.Context, p config.Project, h runtime.RunHandle, ev runtime.RunEvent,
	sc scan) error {
	commits, scanErr := sc.commits, sc.err
	w := s.watched[h.RunID]
	if w == nil || w.last.Type != runtime.RunEventIdle {
		return nil
	}
	run, ok, err := s.liveRun(ctx, h.TaskID, h.RunID)
	if err != nil || !ok || run.State == model.RunReported {
		return err
	}
	unpushed := strings.Join(commits, ", ")
	switch {
	case scanErr != nil:
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: unpushed commits unknown", "err", scanErr)
		unpushed = unpushedUnknown
	case len(commits) == 0:
		unpushed = unpushedNone
	}
	if run.Budget.SecureNudges < SecureNudges && unpushed != unpushedNone {
		name, err := s.secureNudge(ctx, p, run)
		if err != nil {
			return err
		}
		return s.nudge(ctx, p, run, name, func(b *model.Budget) { b.SecureNudges++ })
	}
	cause, unsent := NoStatus, unsentIn(ev)
	if unsent {
		cause = MessageNotSubmitted
	}
	attrs, err := s.keepWorkAttrs(ctx, run.TaskID, unsent || unpushed != unpushedNone)
	if err != nil {
		return err
	}
	detail := fmt.Sprintf("%s%s: %s; unpushed: %s; tail: %s", BlockedDetail, run.Worker.Agent, cause, unpushed,
		model.CapField(ev.LastWords))
	if !unsent && scanErr == nil && attrs[model.AttrResume] == model.AttrTrue {
		if done, err := s.stallResume(ctx, p, run, detail, sc.treeErr); err != nil || done {
			return err
		}
	}
	_, err = s.toOwnerWith(ctx, p, run, model.TaskNeedsOwner, model.StopWorker, attrs, fixedDetail(detail))
	return err
}
