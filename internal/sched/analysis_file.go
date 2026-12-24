package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// flagViolation logs an analysis that opened a PR; the PR already exists, so it stays gated for the owner's go
// (SCENARIOS AF-2).
func (s *Scheduler) flagViolation(p config.Project, run model.Run, res model.Result) {
	s.logFor(p.Name, run.TaskID, run.ID).Warn(AnalysisPRViolationLog, "pr", res.PR)
}

// finishFile ends an analysis that reported a result file once fanind holds the file; without it the task goes to
// the owner and never ends done (SCENARIOS AF-3).
func (s *Scheduler) finishFile(ctx context.Context, p config.Project, run model.Run, res model.Result) error {
	f, err := s.d.Store.TaskFile(ctx, run.TaskID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && f.RunID != run.ID) {
		return s.askOwner(ctx, p, run, model.StopOther, AnalysisNoFileDetail)
	}
	if err != nil {
		return fmt.Errorf("sched: read the result file of %s: %w", run.TaskID, err)
	}
	link := model.ResultPath(run.TaskID)
	if err := s.closeAnalysis(ctx, p, run, AnalysisFileDetail+f.Name+" "+link); err != nil {
		return err
	}
	if s.d.Notify != nil {
		log := s.logFor(p.Name, run.TaskID, run.ID)
		s.note(ctx, log, run, notify.Note{Project: p.Name, TaskID: run.TaskID,
			Text: fmt.Sprintf("analysis %s done: %s", run.TaskID, link)})
	}
	return nil
}
