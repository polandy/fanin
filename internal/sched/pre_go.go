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
func (s *Scheduler) ready(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error {
	if p.PreGoCheck == "" {
		return s.readyVerdict(ctx, p, run, v)
	}
	ref := "#" + strconv.Itoa(v.PR)
	if s.d.PreGo == nil || run.Branch == "" {
		return s.askOwner(ctx, p, run, fmt.Sprintf("%s%s: pre_go_check %q of project %s cannot run without a PreGo "+
			"runner and the run's branch; set both", PreGoFailedDetail, ref, p.PreGoCheck, p.Name))
	}
	if s.inFlight(run.TaskID, model.LeasePreGo) {
		return nil
	}
	req := hook.PreGoRequest{Project: p.Name, PR: v.PR, Path: p.Path, Base: p.Base, Branch: run.Branch,
		Command: p.PreGoCheck, Dir: s.d.StateDir, Host: p.PreGoCheckHost, Head: v.Head,
		Timeout: p.PreGoCheckTimeout.Std()}
	orig := v
	l, actx, err := s.takeLease(ctx, p, run.TaskID, model.LeasePreGo, ref, func(ctx context.Context) error {
		return s.preGoExpired(ctx, p, run, orig)
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(actx, log, func(ctx context.Context) {
		out, err := s.d.PreGo.Run(ctx, req)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.endLease(ctx, l) || s.gone(ctx, run.TaskID) {
				return
			}
			s.retryDone(run.TaskID, model.LeasePreGo)
			switch {
			case err != nil:
				err = s.askOwner(ctx, p, run, PreGoFailedDetail+ref+": "+err.Error())
			case out != "":
				v.Summary += "; " + out
				fallthrough
			default:
				err = s.readyVerdict(ctx, p, run, v)
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: pre-go check of %s for %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

func (s *Scheduler) readyVerdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error {
	v.Ready = true
	if err := s.verdict(ctx, p, run, v); err != nil {
		return err
	}
	if s.goAgain[run.TaskID] {
		return s.startMerge(ctx, p, run.TaskID, false)
	}
	return nil
}

// verdictAttrs are the attrs of the gate_verdict event of v: its state, and for a verdict that waits for the owner's
// go the ready flag, PR and summary.
func verdictAttrs(v model.GateVerdict) model.Attrs {
	attrs := model.Attrs{}
	if v.State != model.VerdictPending {
		attrs[model.AttrVerdict] = string(v.State)
	}
	if v.Ready {
		attrs[model.AttrReady] = model.AttrTrue
		attrs[model.AttrPR] = strconv.Itoa(v.PR)
		if v.Summary != "" {
			attrs[model.AttrSummary] = v.Summary
		}
	}
	return attrs
}
