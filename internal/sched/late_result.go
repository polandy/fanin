package sched

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// adoptLate decides on each late result of a timed-out or handed-over run of t whose latest late_result no pass
// decided on yet (SCENARIOS WD-10): a newer result of the task drops it, else a PR is gated and a pushed branch offered, both
// through the task's live current run.
func (s *Scheduler) adoptLate(ctx context.Context, p config.Project, t model.Task, runs []model.Run) error {
	var cands []model.Run
	for _, r := range runs {
		if r.Result != nil && (r.State == model.RunTimedOut || r.State == model.RunRolledOver) {
			cands = append(cands, r)
		}
	}
	if len(cands) == 0 {
		return nil
	}
	evs, err := s.d.Store.Events(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the events: %w", err)
	}
	late, decided := map[model.RunID]int64{}, map[model.RunID]int64{}
	for _, ev := range evs {
		switch {
		case ev.Type == model.EventLateResult:
			late[ev.RunID] = ev.Seq
		case ev.Type == model.EventReconciled && isLateReason(ev.Detail):
			decided[ev.RunID] = ev.Seq
		}
	}
	for _, r := range cands {
		if late[r.ID] == 0 || decided[r.ID] > late[r.ID] {
			continue
		}
		if err := s.decideLate(ctx, p, t, runs, r); err != nil {
			return err
		}
	}
	return nil
}

// isLateReason reports whether a reconciled detail decided on a late result.
func isLateReason(detail string) bool {
	for _, lead := range []string{ReconcileLateAdopted, ReconcileLateSuperseded, ReconcileLateKept} {
		if strings.HasPrefix(detail, lead) {
			return true
		}
	}
	return false
}

// decideLate drops, adopts or keeps the late result of run r; it waits while the task has no live working run.
func (s *Scheduler) decideLate(ctx context.Context, p config.Project, t model.Task, runs []model.Run,
	r model.Run) error {
	res := *r.Result
	what := fmt.Sprintf("%s (%s)", r.ID, res.Kind)
	for _, o := range runs {
		if o.Number > r.Number && o.Result != nil {
			return s.recordReconciled(ctx, p, t.ID, r.ID, ReconcileLateSuperseded+what, nil)
		}
	}
	cur := runs[len(runs)-1]
	if cur.ID == r.ID || t.State != model.TaskRunning || cur.State != model.RunWorking && cur.State != model.RunStalled {
		return nil
	}
	switch {
	case t.Shape != model.ShapePR || res.Kind != model.ResultDonePR && res.Kind != model.ResultPushed:
		return s.recordReconciled(ctx, p, t.ID, r.ID, ReconcileLateKept+what, nil)
	case res.Kind == model.ResultDonePR:
		return s.recordReconciled(ctx, p, t.ID, r.ID, ReconcileLateAdopted+what, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, cur.ID, res)
		})
	}
	if err := s.recordReconciled(ctx, p, t.ID, r.ID, ReconcileLateAdopted+what, nil); err != nil {
		return err
	}
	return s.nudgeWith(ctx, p, cur, prompt.NudgeLate, prompt.Vars{Hint: res.Branch}, nil, nil)
}
