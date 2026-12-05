package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// The verdict notes of a PR task (SCENARIOS GH-13, GT-7, GT-8, OC-7).
const (
	// GreenDetail leads the gate verdict of a PR that merges without the owner.
	GreenDetail = model.GreenVerdictPrefix
	// AutoNote ends the verdict of a green GitHub PR.
	AutoNote = "auto"
	// DocsAutoNote ends the verdict of a green Gitea docs-only PR.
	DocsAutoNote = "docs-only, auto"
	// OCAutoNote ends the verdict of a green opencode PR under oc_merge auto.
	OCAutoNote = "opencode, auto"
	// OCManualNote ends the verdict of a green opencode PR under oc_merge manual.
	OCManualNote = "oc_merge manual, the owner's go merges"
	// NoCINote ends the verdict of a Gitea PR without any check.
	NoCINote = "no CI, the owner's go merges"
	// LatePRDetail leads the detail of a needs_owner task that takes a PR its worker reported after the ERROR.
	LatePRDetail = "PR reported after the question, gated: "
	// PreGoFailedDetail leads the question of a PR whose pre_go_check failed or could not run.
	PreGoFailedDetail = "pre-go check "
)

// The nudges a red PR gets (SCENARIOS GH-10, CF-2); fix and conflict nudges count against fix_rounds_per_run.
const (
	// ReviewNudges is how many review reds of one run get a nudge; the next one pauses the task.
	ReviewNudges = 3
	// ConflictNudges is how many conflicts of one task get a nudge; the next one pauses the task.
	ConflictNudges = 1
)

// finishPR ends or gates a running PR task by its reported result; other tasks are left alone.
func (s *Scheduler) finishPR(ctx context.Context, p config.Project, ev model.Event) error {
	task, err := s.d.Store.Task(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", ev.TaskID, err)
	}
	if task.Shape != model.ShapePR || (task.State != model.TaskRunning && task.State != model.TaskNeedsOwner) {
		return nil
	}
	run, err := s.d.Store.Run(ctx, ev.RunID)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", ev.RunID, err)
	}
	if run.State != model.RunReported || run.Result == nil {
		return nil
	}
	if task.State == model.TaskNeedsOwner {
		if ok, err := s.takeLatePR(ctx, p, task, run, ev); err != nil || !ok {
			return err
		}
	}
	res := *run.Result
	switch res.Kind {
	case model.ResultDonePR:
		return s.checkHead(ctx, p, run, res.PR)
	case model.ResultCommitted:
		return s.committed(ctx, p, task, run, res)
	case model.ResultIssue:
		return s.closeAnalysis(ctx, p, run, AnalysisIssueDetail+issueRef(res))
	case model.ResultNothing:
		return s.nothingReported(ctx, p, run, res.Text)
	case model.ResultBlocked:
		return s.blocked(ctx, p, task, run, res)
	case model.ResultPushed:
		if ok, err := s.pushedNudge(ctx, p, task, run, res); err != nil || ok {
			return err
		}
	}
	return s.blockAnalysis(ctx, p, run, fmt.Sprintf("reported %s without a PR; a PR task ends with %s", res.Kind,
		model.ResultDonePR))
}

// checkHead reads the PR once in the background; headRead checks its head before the gate (SCENARIOS GH-14).
func (s *Scheduler) checkHead(ctx context.Context, p config.Project, run model.Run, pr int) error {
	if s.d.Gates == nil {
		return s.startGate(ctx, p, run, pr, nil)
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwner(ctx, p, run, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	safego.Go(ctx, log, func(ctx context.Context) {
		head, err := r.PR(ctx, target.Repo, target.Number)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			if err == nil {
				delete(s.headReads, run.TaskID)
				err = s.headRead(ctx, p, run, pr, head)
			} else {
				err = s.headUnreadable(ctx, p, run, ref, err)
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: check the head of %s of %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// headUnreadable reads the head again after gate.RetryInterval while the error is transient, at most
// gate.MaxReadErrors reads in all; a permanent error or the last failed read asks the owner (SCENARIOS GH-28).
func (s *Scheduler) headUnreadable(ctx context.Context, p config.Project, run model.Run, ref string, err error) error {
	s.headReads[run.TaskID]++
	if forge.Transient(err) && s.headReads[run.TaskID] < gate.MaxReadErrors {
		due := s.d.Clock.Now().Add(gate.RetryInterval)
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: head read failed, reading again", "pr", ref,
			"reads", s.headReads[run.TaskID], "err", err)
		return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: TimerHeadRetry, DueAt: due})
			return err
		})
	}
	delete(s.headReads, run.TaskID)
	return s.askOwner(ctx, p, run, fmt.Sprintf("%s%s: head unreadable: %v", GateErrorDetail, ref, err))
}

// fireHeadRetry reads the head of a reported PR again; a task or run that moved on only loses the timer.
func (s *Scheduler) fireHeadRetry(ctx context.Context, p config.Project, t store.Timer, task model.Task,
	runs []model.Run) error {
	if err := s.rearm(ctx, t, time.Time{}, nil); err != nil {
		return err
	}
	if task.State != model.TaskRunning || len(runs) == 0 {
		delete(s.headReads, t.TaskID)
		return nil
	}
	run := runs[len(runs)-1]
	if run.State != model.RunReported || run.Result == nil || run.Result.Kind != model.ResultDonePR {
		delete(s.headReads, t.TaskID)
		return nil
	}
	return s.checkHead(ctx, p, run, run.Result.PR)
}

// headRead blocks a PR whose head is the base, another task's or not the run's branch; else the run adopts the
// head and the gate starts from this read.
func (s *Scheduler) headRead(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil || task.State != model.TaskRunning {
		return err
	}
	why, err := s.headClaim(ctx, p, run, task, pr, head.HeadBranch)
	if err != nil || why != "" {
		if err != nil {
			return err
		}
		return s.blockAnalysis(ctx, p, run, why)
	}
	if run.Branch == "" {
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunBranch(ctx, run.ID, head.HeadBranch)
		})
		if err != nil {
			return fmt.Errorf("sched: adopt the head of %s: %w", run.ID, err)
		}
		run.Branch = head.HeadBranch
	}
	if s.d.Hygiene != nil && s.d.Gates != nil {
		return s.hygieneHead(ctx, p, run, task, pr, head)
	}
	return s.scopeOrGate(ctx, p, run, task, pr, head)
}

// headClaim names why the PR may not be gated for run, or "" when its head is the run's own branch. A task that
// continues a branch or PR accepts only that one (SCENARIOS GH-15).
func (s *Scheduler) headClaim(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head string) (string, error) {
	ref := "#" + strconv.Itoa(pr)
	switch {
	case head == "" || head == p.Base:
		return fmt.Sprintf("%s heads the base branch %s; push a feature branch and open the PR from it", ref, p.Base),
			nil
	case task.PR != 0 && task.PR != pr:
		return fmt.Sprintf("%s is not the task's PR #%d", ref, task.PR), nil
	case task.Branch != "" && task.Branch != head:
		return fmt.Sprintf("%s heads %s, not the task's branch %s", ref, head, task.Branch), nil
	case run.Branch != "" && run.Branch != head:
		return fmt.Sprintf("%s heads %s, not the run's branch %s", ref, head, run.Branch), nil
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return "", fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	for _, t := range tasks {
		if t.ID == run.TaskID || t.State.Terminal() {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return "", fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
		}
		if len(runs) == 0 {
			continue
		}
		last := runs[len(runs)-1]
		if last.Branch == head || (last.Result != nil && last.Result.Kind == model.ResultDonePR && last.Result.PR == pr) {
			return fmt.Sprintf("%s is claimed by task %s", ref, t.ID), nil
		}
	}
	return "", nil
}

// gatedPR applies a final gate answer res of a PR task: green merges or waits for the go, red nudges or stops. v is
// the green verdict record of res; files and filesErr are the PR's changed files when needsFiles asked for them.
func (s *Scheduler) gatedPR(ctx context.Context, p config.Project, run model.Run, task model.Task,
	v model.GateVerdict, res gate.Result, files []string, filesErr error) error {
	ref := "#" + strconv.Itoa(v.PR)
	if err := s.noteQuality(ctx, run.TaskID, res); err != nil {
		return err
	}
	if res.Verdict == gate.Red && res.Cause == gate.CauseOwner {
		return s.needsGo(ctx, p, run, v, res)
	}
	if res.Verdict == gate.Red {
		if err := s.redPR(ctx, p, run, v.PR, res); err != nil {
			return err
		}
		if _, waits := s.slotWaits[run.TaskID]; waits {
			return nil
		}
		return s.redVerdict(ctx, p, run, v, res)
	}
	delete(s.slotWaits, run.TaskID)
	if mockup := mockupOf(task, run, v.PR); mockup != "" {
		approved, err := s.mockupApproved(ctx, run)
		if err != nil {
			return err
		}
		if !approved {
			return s.askMockup(ctx, p, run, mockup)
		}
	}
	auto, note, ok := mergeRule(p, task, res.Verdict)
	if !ok {
		return s.blockAnalysis(ctx, p, run, ref+" "+res.String())
	}
	if auto && IsReleaseTitle(res.Title) {
		auto, note = false, ReleaseNote
		s.bindReady(run.TaskID, res.Head)
	}
	if p.Merge.Policy == config.MergePolicyGo {
		if auto && filesErr != nil {
			return s.askOwner(ctx, p, run, FilesUnreadDetail+ref+": "+filesErr.Error())
		}
		auto, note = s.goRule(p, run.TaskID, res, auto, note, files)
	}
	if auto {
		v.Summary = res.String() + " (" + note + ")"
		if err := s.verdict(ctx, p, run, v); err != nil {
			return err
		}
		return s.startMerge(ctx, p, run.TaskID, false)
	}
	v.Summary = res.String() + "; " + note
	return s.ready(ctx, p, run, v)
}

// redVerdict records the red gate result res of v's PR as a gate_verdict with its reason (SCENARIOS EA-3).
func (s *Scheduler) redVerdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result) error {
	reason, err := gateReason(res.Cause)
	if err != nil {
		return err
	}
	v.State, v.Summary, v.At = model.VerdictRed, res.String(), s.d.Clock.Now()
	detail, err := v.Detail()
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	return s.recordVerdict(ctx, p, run, v, detail, model.Attrs{model.AttrVerdict: string(model.VerdictRed),
		model.AttrReason: string(reason)})
}

// mergeRule says whether a final verdict v merges without the owner and the note of its verdict; ok is false for
// a verdict that never merges.
func mergeRule(p config.Project, task model.Task, v gate.Verdict) (auto bool, note string, ok bool) {
	switch v {
	case gate.GreenDocs:
		return true, DocsAutoNote, true
	case gate.GreenCode:
		return false, GateCodeNote, true
	case gate.NoCI:
		return false, NoCINote, true
	case gate.Green:
		if cmp.Or(task.WorkerKind, p.WorkerKind) != intake.KindOpencode {
			return true, AutoNote, true
		}
		if p.OCMerge == config.OCMergeManual {
			return false, OCManualNote, true
		}
		return true, OCAutoNote, true
	}
	return false, "", false
}

// redPR sends the worker back with a fix, conflict or review nudge while its budget lasts; a closed PR or a gate
// that timed out goes to the owner (SCENARIOS GH-9, GH-10, CF-1, CF-2).
func (s *Scheduler) redPR(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error {
	ref := "#" + strconv.Itoa(pr)
	why := ref + " " + res.String()
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	paused := PausedDetail + run.Worker.Agent + ": " + why
	switch res.Cause {
	case gate.CauseClosed:
		return s.closedPR(ctx, p, run, pr, why)
	case gate.CauseReview, gate.CauseNoReview:
		if cur.Budget.ReviewNudges >= ReviewNudges {
			s.d.Stats.NudgeAvoided()
			detail := fmt.Sprintf("%s; review nudges spent: %d of %d", paused, cur.Budget.ReviewNudges, ReviewNudges)
			if b := s.openBlockers(ctx, p, run, pr); b != "" {
				detail += "; open blockers: " + b
			}
			return s.toOwner(ctx, p, run, model.TaskPaused, detail)
		}
		if waits, err := s.awaitSlot(ctx, p, run); waits || err != nil {
			return err
		}
		hint := s.reviewHint(ctx, p, run, pr, why)
		key := reviewKey(res.Head, hint)
		if s.nudgedReview[run.ID].key == key {
			return s.repoll(ctx, p, run, pr, paused+"; review nudged on this head")
		}
		s.nudgedReview[run.ID] = reviewNudged{key: key}
		return s.nudgeRed(ctx, p, cur, prompt.NudgeReview, prompt.Vars{Hint: hint}, nil, func(b *model.Budget) { b.ReviewNudges++ })
	case gate.CauseConflict, gate.CauseCI:
	case gate.CauseOwner:
		s.bindReady(run.TaskID, res.Head)
		return s.blockAnalysis(ctx, p, run, why)
	case gate.CauseUnposted:
		return s.gateBroken(ctx, p, run, pr, strings.Join(res.Reasons, "; "))
	default:
		return s.blockAnalysis(ctx, p, run, why)
	}
	name := prompt.NudgeFix
	if res.Cause == gate.CauseConflict {
		n, err := s.nudgesOf(ctx, run.TaskID, prompt.NudgeConflict)
		if err != nil {
			return err
		}
		if n >= ConflictNudges {
			s.d.Stats.NudgeAvoided()
			return s.toOwner(ctx, p, run, model.TaskPaused, fmt.Sprintf("%s; still conflicting after %d nudge; "+
				"merge origin/%s by hand", paused, n, p.Base))
		}
		name = prompt.NudgeConflict
	}
	if waits, err := s.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	if cur.Budget.FixRounds >= DiagnosisAfterFixRounds {
		if started, err := s.diagnose(ctx, p, cur, why); err != nil || started {
			return err
		}
	}
	b := cur.Budget
	b.FixRounds++
	if reason, why := spent(b, p.Budgets); reason != "" {
		s.d.Stats.NudgeAvoided()
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunCounts(ctx, cur.ID, b)
		})
		if err != nil {
			return fmt.Errorf("sched: count the fix round of %s: %w", cur.ID, err)
		}
		return s.handOver(ctx, p, cur, reason, why, model.TaskPaused)
	}
	var logTail logReader
	if (name == prompt.NudgeFix || slices.Contains(res.Also, gate.CauseCI)) && s.d.FailLog != nil {
		logTail = func(ctx context.Context) string { return s.failLog(ctx, p, run, pr) }
	}
	v := prompt.Vars{Hint: why, Review: s.alsoReview(ctx, p, run, pr, res)}
	return s.nudgeRed(ctx, p, cur, name, v, logTail, func(b *model.Budget) { b.FixRounds++ })
}

// nudgeRed sends the run back to work and nudges it with the gate's reasons in v.Hint.
func (s *Scheduler) nudgeRed(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
	failLog logReader, count func(*model.Budget)) error {
	if err := s.backToWork(ctx, p, run, v.Hint); err != nil {
		return err
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, name, v, failLog, count)
}

// backToWork moves the run to working and its task to running with the loop state and arms the stall and timeout
// timers again.
func (s *Scheduler) backToWork(ctx context.Context, p config.Project, run model.Run, detail string) error {
	now := s.d.Clock.Now()
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, detail); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, run.TaskID, model.TaskRunning, detail); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: send %s back to work: %w", run.TaskID, err)
	}
	return nil
}
