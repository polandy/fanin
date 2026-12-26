package sched

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// ResumeAdoptDetail is the run_state detail of a reported run sent back to work to take its late done_pr.
const ResumeAdoptDetail = "late done_pr adopted"

// lateOtherPR ends the question about a late done_pr that names a PR a gating task does not own.
const lateOtherPR = ": it names #%d, the task's PR is #%d"

// lateReport is a result a reported run sent after its report: its kind, its PR and the seq of its late_result.
type lateReport struct {
	kind model.ResultKind
	pr   int
	seq  int64
}

// lateOfReport is the newest late_result of run newer than its last result_reported; a zero kind is none.
func (s *Scheduler) lateOfReport(ctx context.Context, run model.Run) (lateReport, error) {
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return lateReport{}, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	var late lateReport
	for _, ev := range evs {
		switch {
		case ev.RunID != run.ID:
		case ev.Type == model.EventResultReported:
			late = lateReport{}
		case ev.Type == model.EventLateResult:
			late = lateReport{kind: model.ResultKind(ev.Detail), seq: ev.Seq}
			if v, ok := ev.Attrs[model.AttrPR]; ok {
				if late.pr, err = strconv.Atoi(v); err != nil {
					return lateReport{}, fmt.Errorf("sched: pr attr %q of late_result %d of run %s: %w", v, ev.Seq, run.ID, err)
				}
			}
		}
	}
	return late, nil
}

// adoptReported sends reported run id back to work and stores its late done_pr for PR pr as its result, so the
// result drives the task as any report does.
func adoptReported(ctx context.Context, tx *store.Tx, id model.RunID, pr int) error {
	if err := tx.SetRunState(ctx, id, model.RunWorking, ResumeAdoptDetail); err != nil {
		return err
	}
	return tx.SetRunResult(ctx, id, model.Result{Kind: model.ResultDonePR, PR: pr})
}

// adoptReportedLate is the safety net for a running or gating task whose live run is reported, no question is open
// and a late result came after the report: a done_pr is adopted, on a gating task only for the task's own PR; any
// other done_pr, and another kind on a running task, asks the owner once (SCENARIOS SC-20, SC-40).
// asked then ends the pass for the task: the move took its timers.
func (s *Scheduler) adoptReportedLate(ctx context.Context, p config.Project, t model.Task, runs []model.Run,
	open bool) (asked bool, err error) {
	if open || t.State != model.TaskRunning && t.State != model.TaskGating || len(runs) == 0 {
		return false, nil
	}
	run := runs[len(runs)-1]
	if run.State != model.RunReported {
		return false, nil
	}
	late, err := s.lateOfReport(ctx, run)
	if err != nil || late.kind == "" {
		return false, err
	}
	adopt := late.kind == model.ResultDonePR && late.pr > 0
	what := fmt.Sprintf("%s (%s)", run.ID, late.kind)
	if t.State == model.TaskGating {
		if wait, err := s.gatingLateWaits(ctx, t.ID, late); wait || err != nil {
			return false, err
		}
		if adopt = adopt && late.pr == t.PR; !adopt {
			what += fmt.Sprintf(lateOtherPR, late.pr, t.PR)
		}
	}
	if done, err := s.lateDecided(ctx, run, late); done || err != nil {
		return false, err
	}
	if adopt {
		return false, s.recordReconciled(ctx, p, t.ID, run.ID, ReconcileLateAdopted+what, func(ctx context.Context, tx *store.Tx) error {
			return adoptReported(ctx, tx, run.ID, late.pr)
		})
	}
	if err := s.askOwner(ctx, p, run, model.StopOther, ReconcileLateAsked+what); err != nil {
		return false, err
	}
	return true, s.recordReconciled(ctx, p, t.ID, run.ID, ReconcileLateAsked+what, nil)
}

// gatingLateWaits reports whether this pass leaves late of gating task id alone: only a done_pr counts there, and a
// turn in flight leaves it to a later pass (SCENARIOS SC-40).
func (s *Scheduler) gatingLateWaits(ctx context.Context, id model.TaskID, late lateReport) (bool, error) {
	if late.kind != model.ResultDonePR {
		return true, nil
	}
	return s.turnInFlight(ctx, id)
}

// lateDecided reports whether an earlier pass already adopted late of run or asked the owner about it.
func (s *Scheduler) lateDecided(ctx context.Context, run model.Run, late lateReport) (bool, error) {
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	return slices.ContainsFunc(evs, func(ev model.Event) bool {
		return ev.Type == model.EventReconciled && ev.RunID == run.ID && ev.Seq > late.seq && isLateReason(ev.Detail)
	}), nil
}

// pendingScopeAnswer is the run's newest answered scope question when its answer came after the run's last report,
// so no step acted on it yet; a leave as is counts only from the owner (SCENARIOS SC-19).
func (s *Scheduler) pendingScopeAnswer(ctx context.Context, run model.Run) (model.OwnerQuestion, bool, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, run.TaskID)
	if err != nil {
		return model.OwnerQuestion{}, false, fmt.Errorf("sched: read the questions of %s: %w", run.TaskID, err)
	}
	var q *model.OwnerQuestion
	for i := len(qs) - 1; i >= 0; i-- {
		if qs[i].RunID == run.ID && (qs[i].Kind == model.QuestionScope || qs[i].Answer == model.ScopeHinted) && qs[i].Answer != "" {
			q = &qs[i]
			break
		}
	}
	if q == nil || q.AnsweredBy != model.AnsweredByOwner && (q.AnsweredBy != model.AnsweredByFanin || q.Answer != model.ScopeWiden && q.Answer != model.ScopeHinted) {
		return model.OwnerQuestion{}, false, nil
	}
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return model.OwnerQuestion{}, false, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	var answered, reported int64
	for _, ev := range evs {
		switch {
		case ev.RunID != run.ID:
		case ev.Type == model.EventQuestionAnswered && strings.HasSuffix(ev.Detail, ": "+q.Answer):
			answered = ev.Seq
		case ev.Type == model.EventResultReported:
			reported = ev.Seq
		}
	}
	return *q, answered > reported, nil
}

// resumeWidened sends a blocked run whose scope was widened, or became a hint, back to work: a done_pr it reported while the run still
// waited becomes its result, else the worker is nudged on (SCENARIOS SC-19).
func (s *Scheduler) resumeWidened(ctx context.Context, p config.Project, run model.Run, q model.OwnerQuestion) error {
	late, err := s.lateOfReport(ctx, run)
	if err != nil {
		return err
	}
	if late.kind != model.ResultDonePR || late.pr == 0 {
		if q.Answer == model.ScopeHinted {
			return s.nudgeOn(ctx, p, run, prompt.NudgeScopeHint, hintFiles(q.WidenPaths))
		}
		return s.nudgeOn(ctx, p, run, prompt.NudgeScopeWidened, strings.Join(q.WidenPaths, ", "))
	}
	if err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return adoptReported(ctx, tx, run.ID, late.pr)
	}); err != nil {
		return fmt.Errorf("sched: adopt the done_pr #%d of run %s: %w", late.pr, run.ID, err)
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: done_pr reported while the scope question was open adopted",
		"pr", late.pr)
	return nil
}

// ownerAnswers lists the task's binding scope answers as "question → answer" lines for the next run's prompt
// (SCENARIOS SC-28); an unreadable store refuses the spawn.
func (s *Scheduler) ownerAnswers(ctx context.Context, id model.TaskID) ([]string, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read the recorded owner answers of %s: %w", id, err)
	}
	var out []string
	for _, q := range qs {
		if q.Binding() {
			out = append(out, q.Question+" → "+q.Answer)
		}
	}
	return out, nil
}

// ownerNotes lists the notes the owner left the task since a worker last started, oldest first: the next run's
// prompt carries them, and the run_started of a run whose worker has a pane ends them (SCENARIOS OA-100).
func (s *Scheduler) ownerNotes(ctx context.Context, id model.TaskID) ([]string, error) {
	notes, err := s.d.Store.TaskEventsOfType(ctx, id, model.EventOwnerNote)
	if err != nil || len(notes) == 0 {
		return nil, err
	}
	started, err := s.d.Store.TaskEventsOfType(ctx, id, model.EventRunStarted)
	if err != nil {
		return nil, err
	}
	var since int64
	for i := len(started) - 1; i >= 0 && since == 0; i-- {
		run, err := s.d.Store.Run(ctx, started[i].RunID)
		if err != nil {
			return nil, fmt.Errorf("read run %s: %w", started[i].RunID, err)
		}
		if run.Worker.Pane != "" {
			since = started[i].Seq
		}
	}
	var out []string
	for _, n := range notes {
		if n.Seq > since {
			out = append(out, n.Detail)
		}
	}
	return out, nil
}
