package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// pushedReport nudges a pushed report, else blocks it: a PR task ends with a PR.
func (s *Scheduler) pushedReport(ctx context.Context, p config.Project, task model.Task, run model.Run) error {
	if ok, err := s.pushedNudge(ctx, p, task, run, *run.Result); err != nil || ok {
		return err
	}
	return s.blockAnalysis(ctx, p, run, model.StopOther, fmt.Sprintf("reported %s without a PR; a PR task ends with %s", run.Result.Kind,
		model.ResultDonePR))
}
