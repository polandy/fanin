package sched

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
)

// ready records the ready verdict of a PR that waits for the owner's go. With a pre_go_check the check runs first
// and its output ends the verdict; a failed or missing check asks the owner and never merges (SCENARIOS GT-8, FP-6).
func (s *Scheduler) ready(ctx context.Context, p config.Project, run model.Run, ref, line string) error {
	if p.PreGoCheck == "" {
		return s.readyVerdict(ctx, p, run, ref, line)
	}
	if s.d.PreGo == nil || run.Branch == "" {
		return s.askOwner(ctx, p, run, fmt.Sprintf("%s%s: pre_go_check %q of project %s cannot run without a PreGo "+
			"runner and the run's branch; set both", PreGoFailedDetail, ref, p.PreGoCheck, p.Name))
	}
	pr, err := strconv.Atoi(strings.TrimPrefix(ref, "#"))
	if err != nil {
		return fmt.Errorf("sched: PR reference %q of task %s is not #<number>: %w", ref, run.TaskID, err)
	}
	if s.inFlight(run.TaskID, model.LeasePreGo) {
		return nil
	}
	req := hook.PreGoRequest{Project: p.Name, PR: pr, Path: p.Path, Base: p.Base, Branch: run.Branch,
		Command: p.PreGoCheck, Dir: s.d.StateDir}
	l, actx, err := s.takeLease(ctx, p, run.TaskID, model.LeasePreGo, ref, func(ctx context.Context) error {
		return s.askLive(ctx, p, run, PreGoFailedDetail+ref+": "+ErrLeaseExpired.Error())
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	safego.Go(actx, log, func(ctx context.Context) {
		out, err := s.d.PreGo.Run(ctx, req)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.endLease(ctx, l) || s.gone(ctx, run.TaskID) {
				return
			}
			switch {
			case err != nil:
				err = s.askOwner(ctx, p, run, PreGoFailedDetail+ref+": "+err.Error())
			case out != "":
				err = s.readyVerdict(ctx, p, run, ref, line+"; "+out)
			default:
				err = s.readyVerdict(ctx, p, run, ref, line)
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: pre-go check of %s for %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

func (s *Scheduler) readyVerdict(ctx context.Context, p config.Project, run model.Run, ref, line string) error {
	if err := s.verdict(ctx, p, run, ReadyDetail+ref+": "+line); err != nil {
		return err
	}
	if s.goAgain[run.TaskID] {
		return s.startMerge(ctx, p, run.TaskID, false)
	}
	return nil
}
