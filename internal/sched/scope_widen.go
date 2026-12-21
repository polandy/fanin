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
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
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

// autoWiden runs owner.AutoWidenTx for files of run's task with the project's settings; q is the scope question
// the widening answers, if any. A refusal for another open task's scope starts the replacement off the loop and
// reports it pending: refused, it runs fallback (SCENARIOS SC-14, SC-27); never in a disjoint project (CH-62).
func (s *Scheduler) autoWiden(ctx context.Context, p config.Project, run model.Run, files []string, why string,
	q *model.OwnerQuestion, fallback func(context.Context) error) (scope.Refusal, bool, error) {
	w := owner.AutoWiden{Task: run.TaskID, RunID: run.ID, Paths: files, Enabled: p.ScopeAutoWiden, Why: why,
		Question: q, Shared: p.ScopeSharedPaths}
	if p.Quality != nil {
		w.GuardPaths = p.Quality.GuardPaths
	}
	var refusal scope.Refusal
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		refusal, err = owner.AutoWidenTx(ctx, tx, w)
		return err
	})
	if err != nil {
		return "", false, fmt.Errorf("sched: widen the scope of %s by %v: %w", run.TaskID, files, err)
	}
	if refusal != scope.RefusedOtherTask || disjoint(p) {
		return holderRefusal(p, refusal), false, nil
	}
	pending, err := s.startReplace(ctx, p, run, files, q, fallback)
	return refusal, pending, err
}

// widenOrAsk widens the scope of run's task by files when the rule lets fanind, else raises one scope question
// with the files and the failed rule (SCENARIOS SC-4, SC-5, SC-8).
func (s *Scheduler) widenOrAsk(ctx context.Context, p config.Project, run model.Run, files []string, why string,
	entry widenEntry) error {
	var refusal scope.Refusal
	ask := func(ctx context.Context) error { return s.askWiden(ctx, p, run, files, refusal) }
	refusal, pending, err := s.autoWiden(ctx, p, run, files, why, nil, ask)
	if err != nil || pending {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if refusal == "" {
		log.InfoContext(ctx, "sched: fanind widened the scope", "paths", files, "why", why)
		if entry == entryBlocked {
			return s.nudgeOn(ctx, p, run, prompt.NudgeScopeWidened, strings.Join(files, ", "))
		}
		return nil
	}
	return ask(ctx)
}

// askWiden raises the scope question on files of run that refusal kept fanind from adding (SCENARIOS SC-5, SC-11).
func (s *Scheduler) askWiden(ctx context.Context, p config.Project, run model.Run, files []string,
	refusal scope.Refusal) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	text := fmt.Sprintf(ScopeAskText, p.Name, run.TaskID, strings.Join(files, ", "), refusal)
	if fits, err := s.widenFits(ctx, p, run.TaskID, files); err != nil {
		return err
	} else if !fits {
		text = fmt.Sprintf(ScopeOverflowText, p.Name, run.TaskID, strings.Join(files, ", "), scope.RefusedEntryCap)
		return s.askOwner(ctx, p, run, text)
	}
	if s.d.Owner == nil {
		return s.askOwner(ctx, p, run, text)
	}
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: run.TaskID, RunID: run.ID, Project: p.Name,
		Kind: model.QuestionScope, Question: text, Options: scopeOptions(), WidenPaths: files}
	_, err = s.d.Owner.AskWith(ctx, q, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil {
			return err
		}
		if err := task.State.CanTransition(model.TaskNeedsOwner); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, run.TaskID, model.TaskNeedsOwner, widenAskDetail+string(refusal)); err != nil {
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
	refusal, pending, err := s.autoWiden(ctx, p, run, q.WidenPaths, fmt.Sprintf(widenWhyAsk, run.ID, q.Question), &q, nil)
	if err != nil {
		return err
	}
	if refusal == scope.RefusedProtected {
		if err := s.nameProtected(ctx, p, q); err != nil {
			return err
		}
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: scope question weighed by fanind",
		"paths", q.WidenPaths, "rule", refusal, "replacement_pending", pending)
	return nil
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
// done_pr it reported meanwhile (SCENARIOS SC-6, SC-19).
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
	if run.State != model.RunReported || run.Result == nil {
		return nil
	}
	q, ok, err := s.pendingScopeAnswer(ctx, run)
	if err != nil || !ok {
		return err
	}
	widen := q.Answer == model.ScopeWiden
	switch {
	case run.Result.Kind == model.ResultBlocked && widen:
		return s.resumeWidened(ctx, p, run, q)
	case run.Result.Kind == model.ResultBlocked:
		return s.blockAnalysis(ctx, p, run, run.Result.Text)
	case run.Result.Kind == model.ResultDonePR && !widen:
		return s.gateScopeRed(ctx, p, run, run.Result.PR)
	}
	return nil
}

// gateScopeRed reads the head of PR pr in the background and gates it with fanin/scope red, so the worker gets
// the red check (SCENARIOS SC-6).
func (s *Scheduler) gateScopeRed(ctx context.Context, p config.Project, run model.Run, pr int) error {
	if s.d.Gates == nil {
		return s.startGate(ctx, p, run, pr, nil)
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		head, err := r.PR(ctx, target.Repo, target.Number)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			if err == nil {
				err = s.startGate(ctx, p, run, pr, withScope(head, forge.StatusFailure, s.d.Clock.Now()))
			} else {
				err = s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: gate %s of %s with the scope left as is: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// scopeBlocked reads the files of the task's PR in the background when a blocked report may stem from a red
// fanin/scope; files outside the scope go to widenOrAsk instead of the stuck question. It reports whether it
// took the report (SCENARIOS SC-8).
func (s *Scheduler) scopeBlocked(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) (bool, error) {
	if s.d.Gates == nil || s.d.Scopes == nil || len(task.AllowedPaths) == 0 {
		return false, nil
	}
	pr, err := s.heldPR(ctx, task)
	if err != nil || pr == 0 {
		return false, err
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return true, s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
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
				err = s.askOwnerErr(ctx, p, run, err, fmt.Sprintf(scopeFilesDetail, ref)+err.Error())
			case len(outside) > 0:
				err = s.widenOrAsk(ctx, p, run, outside, fmt.Sprintf(widenWhyBlocked, pr), entryBlocked)
			default:
				err = s.blockAnalysis(ctx, p, run, res.Text)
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

// prFilesOutside reads the files of target with r and returns those outside allowed, less the shared paths the PR
// tightens; a forge without patches leaves them outside (SCENARIOS SC-34).
func prFilesOutside(ctx context.Context, r gate.Reader, target gate.Target, allowed, shared []string) ([]string,
	error) {
	files, err := r.Files(ctx, target.Repo, target.Number)
	if err != nil {
		return nil, err
	}
	out := scope.Outside(allowed, files)
	pr, ok := r.(forge.Patches)
	if !ok || !slices.ContainsFunc(out, func(f string) bool { return slices.Contains(shared, f) }) {
		return out, nil
	}
	patches, err := pr.Patches(ctx, target.Repo, target.Number)
	if err != nil {
		return nil, fmt.Errorf("sched: read the diff of %s#%d for its shared paths: %w", target.Repo, target.Number, err)
	}
	return scope.DropTightened(shared, out, patches), nil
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
