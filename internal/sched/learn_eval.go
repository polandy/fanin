package sched

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// Log messages and reasons of the learn evaluation (SCENARIOS LR-11 to LR-14).
const (
	learnEvaluated   = "learn fix evaluated"
	entryEvaluated   = "lessons entry evaluated"
	entryRemoved     = "lessons entry removed: its cause did not drop after its window"
	learnRevertNote  = "%s: learn fixes for the red cause %s did not help twice, so learn task %s reverts their instruction changes and keeps only mechanical checks. No answer needed."
	learnFollowQueue = "learn follow-up task queued"
)

// evaluateLearn judges the merged learn fixes, check tasks and lessons entries of every project whose window has
// passed and queues a curate task where one is due.
// Evaluation is advisory: an unreadable store is logged and judged again next pass (SCENARIOS LR-11).
func (s *Scheduler) evaluateLearn(ctx context.Context) {
	for _, p := range s.projects {
		log := s.logFor(p.Name, "", "")
		if p.Learn.On() {
			if err := s.evaluateFixes(ctx, p); err != nil {
				log.WarnContext(ctx, "sched: learn evaluation failed; judged again next pass", "err", err)
			}
			if err := s.curate(ctx, p); err != nil {
				log.WarnContext(ctx, "sched: curate trigger failed; checked again next pass", "err", err)
			}
		}
		if p.Quality != nil {
			if err := s.evaluateChecks(ctx, p); err != nil {
				log.WarnContext(ctx, "sched: check evaluation failed; judged again next pass", "err", err)
			}
		}
		if p.Lessons.MemoryChars > 0 {
			if err := s.evaluateEntries(ctx, p); err != nil {
				log.WarnContext(ctx, "sched: lessons evaluation failed; judged again next pass", "err", err)
			}
		}
	}
}

// rates reads the reds of cause per task in the window before merged and since it, up to now.
func (s *Scheduler) rates(ctx context.Context, project string, cause model.RedCause, merged time.Time,
	window time.Duration, now time.Time) (before, after learn.Rate, err error) {
	if before, err = s.rate(ctx, project, cause, merged.Add(-window), merged); err != nil {
		return before, after, err
	}
	after, err = s.rate(ctx, project, cause, merged, now)
	return before, after, err
}

func (s *Scheduler) rate(ctx context.Context, project string, cause model.RedCause, from, to time.Time) (learn.Rate, error) {
	reds, err := s.d.Store.CauseCount(ctx, project, cause, from, to)
	if err != nil {
		return learn.Rate{}, err
	}
	n, err := s.d.Store.TasksCreated(ctx, project, from, to)
	if err != nil {
		return learn.Rate{}, err
	}
	return learn.Rate{Reds: reds, Tasks: n}, nil
}

func (s *Scheduler) evaluateFixes(ctx context.Context, p config.Project) error {
	now := s.d.Clock.Now()
	merged, err := s.d.Store.LearnMerged(ctx, p.Name)
	if err != nil {
		return err
	}
	for _, r := range merged {
		window := r.Window
		if window <= 0 {
			window = p.Lessons.Window.Std()
		}
		final := r.Verdict != "" && r.Verdict != model.VerdictInconclusive || r.Evaluations >= learn.MaxEvaluations
		if final || !learn.Due(r.MergedAt, window, r.Evaluations, now) {
			continue
		}
		before, after, err := s.rates(ctx, p.Name, r.Cause, r.MergedAt, window, now)
		if err != nil {
			return err
		}
		if err := s.judgeFix(ctx, p, r, learn.Evaluate(before, after, p.Learn.MinTasks, p.Learn.MinDrop), before, after); err != nil {
			return err
		}
	}
	return nil
}

// judgeFix records verdict v of fix r; an ineffective fix also queues its follow-up or revert task in the same
// transaction, unless a learn task of the cause is open, which leaves the fix for the next pass (LR-12, LR-13).
func (s *Scheduler) judgeFix(ctx context.Context, p config.Project, r model.LearnRow, v model.LearnVerdict,
	before, after learn.Rate) error {
	evals := r.Evaluations
	if v == model.VerdictInconclusive {
		evals++
	}
	var evidence []model.RedEvidence
	if v == model.VerdictIneffective && r.Kind != model.LearnRevert {
		var err error
		if evidence, err = s.d.Store.RedEvidence(ctx, p.Name, r.Cause, r.MergedAt, s.d.Clock.Now(),
			p.Learn.Evidence); err != nil {
			return err
		}
	}
	var queued model.LearnRow
	var queuedID model.TaskID
	skipped := false
	skip := learnSkip{}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		queuedID, skipped, skip = "", false, learnSkip{}
		rows, err := tx.LearnOf(ctx, p.Name, r.Cause)
		if err != nil {
			return err
		}
		if v == model.VerdictIneffective && r.Kind != model.LearnRevert {
			if st, _ := learn.Decide(rows, tx.Now(), r.Window); st == learn.Open || len(p.Learn.AllowedPaths) == 0 {
				skipped = true
				return nil
			}
			if r.Kind != model.LearnFollowUp {
				if skip, err = learnLimit(ctx, tx, p, r.TaskID); err != nil {
					return err
				}
				// An open breaker drops the follow-up; a cap only delays it, so the fix stays unjudged.
				if skip.reason == skipBreaker {
					return tx.SetLearnVerdict(ctx, r.TaskID, v, evals)
				}
				if skip.reason != "" {
					return nil
				}
			}
			if queuedID, queued, err = s.queueFollowUp(ctx, tx, p, rows, r, evidence, before, after); err != nil {
				return err
			}
		}
		return tx.SetLearnVerdict(ctx, r.TaskID, v, evals)
	})
	if err != nil {
		return fmt.Errorf("sched: judge learn task %s: %w", r.TaskID, err)
	}
	s.learnSkipped(ctx, p, string(r.Cause), skip)
	if skip.reason != "" && skip.reason != skipBreaker {
		return nil
	}
	log := s.logFor(p.Name, r.TaskID, "")
	if skipped {
		log.WarnContext(ctx, "sched: learn fix is ineffective but no follow-up can be queued now (a learn task of the "+
			"cause is open, or learn.allowed_paths is empty); judged again next pass", "cause", r.Cause)
		return nil
	}
	log.InfoContext(ctx, learnEvaluated, "cause", r.Cause, "verdict", v, "before_reds", before.Reds,
		"before_tasks", before.Tasks, "after_reds", after.Reds, "after_tasks", after.Tasks)
	if queuedID == "" {
		return nil
	}
	s.logFor(p.Name, queuedID, "").InfoContext(ctx, learnFollowQueue, "cause", r.Cause, "kind", queued.Kind,
		"parent", r.TaskID)
	if queued.Kind == model.LearnRevert {
		n := notify.Note{Project: p.Name, TaskID: queuedID, Text: fmt.Sprintf(learnRevertNote, p.Name, r.Cause, queuedID)}
		if err := s.d.Notify.Notify(ctx, n); err != nil {
			s.logFor(p.Name, queuedID, "").ErrorContext(ctx, "sched: revert note failed", "err", err)
		}
	}
	return nil
}

// queueFollowUp creates the task after the ineffective fix r: a follow-up, or a revert when r is itself a follow-up.
func (s *Scheduler) queueFollowUp(ctx context.Context, tx *store.Tx, p config.Project, rows []model.LearnRow,
	r model.LearnRow, evidence []model.RedEvidence, before, after learn.Rate) (model.TaskID, model.LearnRow, error) {
	f := learn.FollowUp{Vars: learn.Vars{Project: p.Name, Cause: r.Cause, Threshold: p.Learn.Threshold,
		Window: r.Window, AllowedPaths: p.Learn.AllowedPaths, Evidence: evidence}, First: r, Before: before,
		After: after, MinDrop: p.Learn.MinDrop}
	kind, title, text, dropped := model.LearnFollowUp, learn.FollowUpTitle(r.Cause), "", 0
	if r.Kind == model.LearnFollowUp {
		kind, title = model.LearnRevert, learn.RevertTitle(r.Cause)
		if i := slices.IndexFunc(rows, func(o model.LearnRow) bool { return o.TaskID == r.Parent }); i >= 0 {
			f.First, f.Second = rows[i], r
		} else {
			f.Second = r
		}
		text, dropped = learn.RevertText(f)
	} else {
		text, dropped = learn.FollowUpText(f)
	}
	id, err := tx.NextTaskID(ctx, p.Name)
	if err != nil {
		return "", model.LearnRow{}, err
	}
	task := model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: title, Prompt: text, OwnerTask: true,
		Priority: model.PriorityHigh, Labels: []string{model.LabelLearn}, AllowedPaths: p.Learn.AllowedPaths}
	if err := tx.CreateTask(ctx, task); err != nil {
		return "", model.LearnRow{}, err
	}
	row := model.LearnTask{TaskID: id, Project: p.Name, Cause: r.Cause, Count: after.Reds,
		Threshold: p.Learn.Threshold, Window: r.Window, Dropped: dropped, Kind: kind, Parent: r.TaskID}
	if err := tx.CreateLearn(ctx, row); err != nil {
		return "", model.LearnRow{}, err
	}
	return id, model.LearnRow{LearnTask: row}, nil
}

// evaluateEntries removes every lessons entry whose cause did not drop after its window; an effective entry is
// marked judged and an inconclusive one tried again next window, at most learn.MaxEvaluations times (LR-14).
func (s *Scheduler) evaluateEntries(ctx context.Context, p config.Project) error {
	now, window := s.d.Clock.Now(), p.Lessons.Window.Std()
	entries, err := s.d.Store.LearnEntries(ctx, p.Name)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.EvaluatedAt.IsZero() || e.Evaluations >= learn.MaxEvaluations || !e.Cause.Lesson() ||
			!learn.Due(e.MergedAt, window, e.Evaluations, now) {
			continue
		}
		before, after, err := s.rates(ctx, p.Name, e.Cause, e.MergedAt, window, now)
		if err != nil {
			return err
		}
		v := learn.Evaluate(before, after, p.Learn.MinTasks, p.Learn.MinDrop)
		err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			switch v {
			case model.VerdictIneffective:
				return tx.DeleteLearnEntry(ctx, p.Name, e.ID)
			case model.VerdictEffective:
				return tx.SetLearnEntryEvaluation(ctx, p.Name, e.ID, e.Evaluations, true)
			}
			return tx.SetLearnEntryEvaluation(ctx, p.Name, e.ID, e.Evaluations+1, false)
		})
		if err != nil {
			return fmt.Errorf("sched: judge lessons entry %d: %w", e.ID, err)
		}
		msg := entryEvaluated
		if v == model.VerdictIneffective {
			msg = entryRemoved
		}
		s.logFor(p.Name, e.TaskID, "").InfoContext(ctx, msg, "entry", e.ID, "cause", e.Cause, "verdict", v,
			"before_reds", before.Reds, "before_tasks", before.Tasks, "after_reds", after.Reds,
			"after_tasks", after.Tasks)
	}
	return nil
}
