package sched

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	// ScopeAskText is the scope question fanind raises when its rule refuses a widening: project, task, the
	// files and the failed rule (SCENARIOS SC-5).
	ScopeAskText = "%s %s: fanin/scope is red on %s, which fanind does not add itself: %s. Widen allowed_paths?"
	// ScopeOverflowText is the stuck question raised when no compaction brings allowed_paths plus the files under
	// the cap, so no widen option could succeed: project, task, the files and the overflow (SCENARIOS SC-11).
	ScopeOverflowText = "%s %s: fanin/scope is red on %s, and %s even compacted into globs. Replace allowed_paths " +
		"with broader globs (fanin task scope) or split the task."
	// widenWhyGate says why fanind widened at the gate: the PR.
	widenWhyGate = "fanin/scope red on #%d"
	// widenWhyBlocked says why fanind widened on a blocked report: the PR.
	widenWhyBlocked = "blocked report with fanin/scope red on #%d"
	// widenWhyPush says why fanind widened on a blocked report naming the files a push was refused on: the run.
	widenWhyPush = "push of run %s refused outside allowed_paths"
	// widenWhyAsk says why fanind widened on a worker's scope question: the run.
	widenWhyAsk = "scope question of run %s: %s"
	// scopeProtectedText ends a worker's scope question the owner must answer because paths are protected.
	scopeProtectedText = " [fanind does not widen on its own, protected: %s]"
	// scopeRaisedMarker is in every scope question fanind raises itself after its rule refused; fanind never weighs
	// those again as a worker's question.
	scopeRaisedMarker = ": fanin/scope is red on "
	// scopeFilesDetail leads the owner note on PR files fanind could not read.
	scopeFilesDetail = "files not read for %s: "
	// widenAskDetail is the task_state detail of a task waiting on a refused widening.
	widenAskDetail = "scope question: "
)

// widenEntry is where a red scope reached fanind; it says what follows a widening.
type widenEntry int

const (
	// entryGate is a red fanin/scope found before the gate; the repost goes on with the gate.
	entryGate widenEntry = iota
	// entryBlocked is a blocked report while fanin/scope is red; the worker is nudged on.
	entryBlocked
)

// scopeOptions are the options of a scope question fanind raises.
func scopeOptions() []model.Option {
	return []model.Option{
		{Label: model.ScopeWiden, Description: "add the files to allowed_paths, post fanin/scope again and go on"},
		{Label: model.ScopeLeave, Description: "change nothing"},
	}
}

// widening is one request fanind weighs: the files, what asked for them, the scope question it answers, if any, and
// done, which gets the failed rule or "" once it is weighed. A replacement of the task calls no done. hinted runs
// instead of all that when allowed_paths are only a hint.
type widening struct {
	files    []string
	why      string
	question *model.OwnerQuestion
	done     func(context.Context, scope.Refusal) error
	hinted   func(context.Context, config.Project) error
}

// autoWiden runs owner.AutoWidenTx for w of run's task with the project's settings. A refusal for another open
// task's scope is weighed again with the companion facts and the holders' diffs, read off the loop, before anything else
// follows (SCENARIOS SC-37, SC-41); without a base reader it is final.
func (s *Scheduler) autoWiden(ctx context.Context, p config.Project, run model.Run, w widening) error {
	if took, err := s.asHint(ctx, run, w); took || err != nil {
		return err
	}
	refusal, err := s.widenTx(ctx, p, run, w, nil, nil)
	if err != nil {
		return err
	}
	if refusal == scope.RefusedOtherTask && s.d.Clashes != nil {
		return s.startCompanions(ctx, p, run, w)
	}
	return s.widenRefused(ctx, p, run, w, refusal)
}

// widenRefused goes on with the weighed refusal, "" for a pass: the refusal of a worker's question is recorded with
// its rule (SC-46), then another open task's scope starts the replacement off the loop, which calls done when it is
// refused (SCENARIOS SC-14, SC-27); never in a sideBySide project (CH-62, CH-93).
func (s *Scheduler) widenRefused(ctx context.Context, p config.Project, run model.Run, w widening,
	refusal scope.Refusal) error {
	if err := s.recordRefused(ctx, w.question, holderRefusal(p, refusal)); err != nil {
		return err
	}
	if refusal == scope.RefusedOtherTask && !sideBySide(p) {
		pending, err := s.startReplace(ctx, p, run, w.files, w.question,
			func(ctx context.Context) error { return s.hintedDone(ctx, run, w, refusal) })
		if err != nil || pending {
			return err
		}
	}
	return w.done(ctx, holderRefusal(p, refusal))
}

// widenOrAsk widens the scope of run's task by files when the rule lets fanind, else raises one scope question
// with the files, the failed rule and head, the one whose files were read, if any (SCENARIOS SC-4, SC-5, SC-8).
func (s *Scheduler) widenOrAsk(ctx context.Context, p config.Project, run model.Run, files []string, head, why string,
	entry widenEntry) error {
	return s.autoWiden(ctx, p, run, widening{files: files, why: why,
		hinted: func(ctx context.Context, p config.Project) error {
			if entry == entryBlocked {
				return s.goOnHinted(ctx, p, run, files)
			}
			return s.repostScope(ctx, p, run.TaskID)
		},
		done: func(ctx context.Context, refusal scope.Refusal) error {
			if refusal != "" {
				return s.askWiden(ctx, p, run, files, head, refusal)
			}
			s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: fanind widened the scope", "paths", files,
				"why", why)
			if entry == entryBlocked {
				return s.nudgeOn(ctx, p, run, prompt.NudgeScopeWidened, strings.Join(files, ", "))
			}
			return nil
		}})
}

// askWiden raises the scope question on files of run that refusal kept fanind from adding (SCENARIOS SC-5, SC-11).
func (s *Scheduler) askWiden(ctx context.Context, p config.Project, run model.Run, files []string, head string,
	refusal scope.Refusal) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	text := fmt.Sprintf(ScopeAskText, p.Name, run.TaskID, strings.Join(files, ", "), refusal)
	if fits, err := s.widenFits(ctx, p, run.TaskID, files); err != nil {
		return err
	} else if !fits {
		text = fmt.Sprintf(ScopeOverflowText, p.Name, run.TaskID, strings.Join(files, ", "), scope.RefusedEntryCap)
		return s.askOwner(ctx, p, run, model.StopScope, text)
	}
	if s.d.Owner == nil {
		return s.askOwner(ctx, p, run, model.StopScope, text)
	}
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: run.TaskID, RunID: run.ID, Project: p.Name,
		Kind: model.QuestionScope, Cause: model.StopScope, Question: text, Options: scopeOptions(), WidenPaths: files,
		Head: head}
	_, err = s.d.Owner.AskWith(ctx, q, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil {
			return err
		}
		if err := task.State.CanTransition(model.TaskNeedsOwner); err != nil {
			return err
		}
		if err := tx.SetTaskStateCause(ctx, run.TaskID, model.TaskNeedsOwner, model.StopScope, widenAskDetail+string(refusal)); err != nil {
			return err
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return fmt.Errorf("sched: ask the owner to widen the scope of %s: %w", run.TaskID, err)
	}
	log.InfoContext(ctx, "sched: scope question raised", "paths", files, "rule", refusal)
	return nil
}

// widenFits reports whether allowed_paths of the task plus files stay within the cap after compaction.
func (s *Scheduler) widenFits(ctx context.Context, p config.Project, id model.TaskID, files []string) (bool, error) {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s to check its scope: %w", id, err)
	}
	var guard []string
	if p.Quality != nil {
		guard = p.Quality.GuardPaths
	}
	_, err = scope.Merge(task.AllowedPaths, files, guard)
	return err == nil, nil
}

// nudgeOn sets a reported run working again, arms its timers and nudges it with name and hint.
func (s *Scheduler) nudgeOn(ctx context.Context, p config.Project, run model.Run, name prompt.Name,
	hint string) error {
	now := s.d.Clock.Now()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(name)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: set run %s working again: %w", run.ID, err)
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, name, prompt.Vars{Hint: hint}, nil, nil)
}

// scopeAsked lets fanind answer a worker's open scope question itself when the rule passes; a refusal leaves it
// to the owner (SCENARIOS SC-8).
func (s *Scheduler) scopeAsked(ctx context.Context, p config.Project, ev model.Event) error {
	q, err := s.d.Store.OpenTaskQuestion(ctx, ev.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sched: read the open question of %s: %w", ev.TaskID, err)
	}
	if owner.OnlyScope(q) {
		if _, hint, err := s.scopeIsHint(ctx, ev.TaskID); err != nil {
			return err
		} else if hint {
			return s.closeHinted(ctx, ev.TaskID)
		}
	}
	if q.Kind != model.QuestionScope || q.RunID == "" || q.RunID != ev.RunID {
		return nil
	}
	run, err := s.d.Store.Run(ctx, q.RunID)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", q.RunID, err)
	}
	if run.State.Terminal() {
		return nil
	}
	if strings.Contains(q.Question, scopeRaisedMarker) {
		return nil
	}
	if q.Recommended < 0 || q.Recommended >= len(q.Options) || q.Options[q.Recommended].Label != model.ScopeWiden {
		return nil
	}
	return s.autoWiden(ctx, p, run, widening{files: q.WidenPaths, why: fmt.Sprintf(widenWhyAsk, run.ID, q.Question),
		question: &q, hinted: func(ctx context.Context, _ config.Project) error { return s.closeHinted(ctx, run.TaskID) },
		done: func(ctx context.Context, refusal scope.Refusal) error {
			s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: scope question weighed by fanind",
				"paths", q.WidenPaths, "rule", refusal)
			if refusal == scope.RefusedProtected {
				return s.nameProtected(ctx, p, q)
			}
			return nil
		}})
}

// nameProtected appends the protected paths of q to its text, once, so the owner sees why fanind left it open.
func (s *Scheduler) nameProtected(ctx context.Context, p config.Project, q model.OwnerQuestion) error {
	var guard []string
	if p.Quality != nil {
		guard = p.Quality.GuardPaths
	}
	text := q.Question + fmt.Sprintf(scopeProtectedText, strings.Join(scope.Protected(guard, q.WidenPaths), ", "))
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetQuestionText(ctx, q.ID, text)
	})
	if err != nil {
		return fmt.Errorf("sched: name the protected paths in question %s of %s: %w", q.ID, q.TaskID, err)
	}
	return nil
}

// scopeQuestionOpen reports whether run has a scope question the owner has not answered; its blocked report waits
// for the answer (SCENARIOS SC-15).
func (s *Scheduler) scopeQuestionOpen(ctx context.Context, run model.Run) (bool, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the questions of %s: %w", run.TaskID, err)
	}
	return slices.ContainsFunc(qs, func(q model.OwnerQuestion) bool {
		return q.Kind == model.QuestionScope && q.RunID == run.ID && q.Answer == ""
	}), nil
}

// scopeAnswered goes on once the owner's answer to the run's scope question is the last one the run waited for:
// leave as is gates the PR with fanin/scope red, a widening of a blocked run sends it back to work, adopting a
// done_pr it reported meanwhile (SCENARIOS SC-6, SC-19). A question superseded by the scope mode resumes the blocked run
// or posts fanin/scope again (SCENARIOS SC-60).
func (s *Scheduler) scopeAnswered(ctx context.Context, p config.Project, ev model.Event) error {
	if ev.RunID == "" {
		return nil
	}
	task, err := s.d.Store.Task(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", ev.TaskID, err)
	}
	if task.State != model.TaskRunning {
		return nil
	}
	run, err := s.d.Store.Run(ctx, ev.RunID)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", ev.RunID, err)
	}
	if err := s.rearmWorking(ctx, p, task, run); err != nil {
		return err
	}
	if left, err := s.headLeftRed(ctx, p, task, run); left || err != nil {
		return err
	}
	if run.State != model.RunReported || run.Result == nil {
		return nil
	}
	q, ok, err := s.pendingScopeAnswer(ctx, run)
	if err != nil || !ok {
		return err
	}
	widen, hinted := q.Answer == model.ScopeWiden, q.Answer == model.ScopeHinted
	switch {
	case run.Result.Kind == model.ResultBlocked && (widen || hinted):
		return s.resumeWidened(ctx, p, run, q)
	case run.Result.Kind == model.ResultBlocked:
		return s.blockAnalysis(ctx, p, run, blockedCause(run.Result.Reason), run.Result.Text)
	case run.Result.Kind == model.ResultDonePR && hinted:
		return s.repostScope(ctx, p, run.TaskID)
	case run.Result.Kind == model.ResultDonePR && !widen:
		return s.gateScopeRed(ctx, p, run, run.Result.PR, q.Head)
	}
	return nil
}

// scopeBlocked reads the files of the task's PR in the background when a blocked report may stem from a red
// fanin/scope; files outside the scope go to widenOrAsk instead of the stuck question. It reports whether it
// took the report (SCENARIOS SC-8).
func (s *Scheduler) scopeBlocked(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) (bool, error) {
	if s.d.Gates == nil || s.d.Scopes == nil || len(task.AllowedPaths) == 0 || p.ScopeAdvises(task) {
		return false, nil
	}
	pr, err := s.heldPR(ctx, task)
	if err != nil || pr == 0 {
		return false, err
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return true, s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		outside, err := prFilesOutside(ctx, r, target, task.AllowedPaths, p.ScopeSharedPaths)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			switch {
			case err != nil:
				err = s.askOwnerErr(ctx, p, run, model.StopOther, err, fmt.Sprintf(scopeFilesDetail, ref)+err.Error())
			case len(outside) > 0:
				err = s.widenOrAsk(ctx, p, run, outside, "", fmt.Sprintf(widenWhyBlocked, pr), entryBlocked)
			default:
				err = s.blockAnalysis(ctx, p, run, blockedCause(res.Reason), res.Text)
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: weigh the blocked report of %s against %s: %w", run.TaskID, ref, err))
			}
		})
	})
	return true, nil
}

// heldPR is the PR the task holds: the newest run that reported one, else the task's own; 0 is none
// (SCENARIOS SC-7).
func (s *Scheduler) heldPR(ctx context.Context, task model.Task) (int, error) {
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil {
		return 0, fmt.Errorf("sched: read the runs of %s: %w", task.ID, err)
	}
	for i := len(runs) - 1; i >= 0; i-- {
		if r := runs[i].Result; r != nil && r.PR > 0 {
			return r.PR, nil
		}
	}
	if held, ok := model.HeldPR(task, runs); ok && held.PR > 0 {
		return held.PR, nil
	}
	return 0, nil
}

// latestRun reads the newest run of task id.
func (s *Scheduler) latestRun(ctx context.Context, id model.TaskID) (model.Run, error) {
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return model.Run{}, fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	if len(runs) == 0 {
		return model.Run{}, fmt.Errorf("sched: task %s has no run: %w", id, store.ErrNotFound)
	}
	return runs[len(runs)-1], nil
}
