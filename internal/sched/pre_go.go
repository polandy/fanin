package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
)

// ready records the ready verdict of a PR that waits for the owner's go. With a pre_go_check the check runs first
// and its output ends the verdict; a failed or missing check asks the owner and never merges (SCENARIOS GT-8, FP-6);
// one past its lease runs again (SCENARIOS MG-22).
func (s *MergeQueue) ready(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error {
	if p.PreGoCheck == "" {
		return s.readyVerdict(ctx, p, run, v)
	}
	ref := "#" + strconv.Itoa(v.PR)
	if s.d.PreGo == nil || run.Branch == "" {
		return s.host.askOwner(ctx, p, run, model.StopOther, fmt.Sprintf("%s%s: pre_go_check %q of project %s cannot run without a PreGo "+
			"runner and the run's branch; set both", PreGoFailedDetail, ref, p.PreGoCheck, p.Name))
	}
	if s.host.inFlight(run.TaskID, model.LeasePreGo) {
		return nil
	}
	req := hook.PreGoRequest{Project: p.Name, PR: v.PR, Path: p.Path, Base: p.Base, Branch: run.Branch,
		Command: p.PreGoCheck, Dir: s.d.StateDir, Host: p.PreGoCheckHost, Head: v.Head,
		Timeout: p.PreGoCheckTimeout.Std()}
	orig := v
	l, actx, err := s.host.takeLease(ctx, p, run.TaskID, model.LeasePreGo, ref, func(ctx context.Context) error {
		return s.host.preGoExpired(ctx, p, run, orig)
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.host.goCounted(actx, log, func(ctx context.Context) {
		out, err := s.d.PreGo.Run(ctx, req)
		s.host.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.host.endLease(ctx, l) || s.host.gone(ctx, run.TaskID) {
				return
			}
			s.host.retryDone(run.TaskID, model.LeasePreGo)
			switch {
			case err != nil:
				err = s.host.askOwner(ctx, p, run, model.StopOther, PreGoFailedDetail+ref+": "+err.Error())
			case out != "":
				v.Summary += "; " + out
				fallthrough
			default:
				err = s.readyVerdict(ctx, p, run, v)
			}
			if err != nil {
				s.host.fail(ctx, fmt.Errorf("sched: pre-go check of %s for %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

func (s *MergeQueue) readyVerdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error {
	v.Ready = true
	if err := s.host.verdict(ctx, p, run, v); err != nil {
		return err
	}
	if s.goAgain[run.TaskID] {
		s.allowAsked(run.TaskID)
		return s.startMerge(ctx, p, run.TaskID, false)
	}
	return nil
}
