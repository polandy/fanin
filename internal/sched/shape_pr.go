package sched

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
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
	// LatePRDetail leads the detail of a needs_owner task that takes a PR its worker reported after the move.
	LatePRDetail = "PR reported after the question, gated: "
	// PreGoFailedDetail leads the question of a PR whose pre_go_check failed or could not run.
	PreGoFailedDetail = "pre-go check "
)

// The nudges a red PR gets (SCENARIOS GH-10, CF-2); fix and conflict nudges count against fix_rounds_per_run.
const (
	// ReviewNudges is how many review reds of one run get a nudge; the next one pauses the task.
	ReviewNudges = 3
	// ConflictNudges is how many conflicts of one task are nudged before the PR is read again to confirm the conflict.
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
		return s.clashHold(ctx, p, task, run, res.PR, func(cur model.Run) error { return s.checkHead(ctx, p, cur, res.PR) })
	case model.ResultCommitted:
		return s.committed(ctx, p, task, run, res)
	case model.ResultIssue:
		return s.closeAnalysis(ctx, p, run, AnalysisIssueDetail+issueRef(res))
	case model.ResultNothing:
		if err := s.flagOffTopicNothing(ctx, p, task, run, res.Text); err != nil {
			return err
		}
		return s.nothingReported(ctx, p, run, res.Text)
	case model.ResultBlocked:
		return s.blocked(ctx, p, task, run, res)
	case model.ResultPushed:
		if s.opensBranch(p) {
			return s.openPushed(ctx, p, task, run, res)
		}
		if task.PR > 0 {
			return s.clashHold(ctx, p, task, run, task.PR, func(cur model.Run) error { return s.pushedReport(ctx, p, task, cur) })
		}
		return s.pushedReport(ctx, p, task, run)
	}
	return s.blockAnalysis(ctx, p, run, fmt.Sprintf("reported %s without a PR; a PR task ends with %s", res.Kind,
		model.ResultDonePR))
}

// pushedReport nudges a pushed report, else blocks it: a PR task ends with a PR.
func (s *Scheduler) pushedReport(ctx context.Context, p config.Project, task model.Task, run model.Run) error {
	if ok, err := s.pushedNudge(ctx, p, task, run, *run.Result); err != nil || ok {
		return err
	}
	return s.blockAnalysis(ctx, p, run, fmt.Sprintf("reported %s without a PR; a PR task ends with %s", run.Result.Kind,
		model.ResultDonePR))
}

// checkHead reads the PR once in the background; headRead checks its head before the gate (SCENARIOS GH-14).
func (s *Scheduler) checkHead(ctx context.Context, p config.Project, run model.Run, pr int) error {
	if s.d.Gates == nil {
		return s.startGate(ctx, p, run, pr, nil)
	}
	if held, err := s.rateHeld(ctx, p, run, TimerHeadRetry); held || err != nil {
		return err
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

// headRead blocks a PR whose head is the base or another task's; else the run adopts the
// head and the gate starts from this read.
func (s *Scheduler) headRead(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil || task.State != model.TaskRunning {
		return err
	}
	why, foreign, err := s.headClaim(ctx, p, run, task, pr, head.HeadBranch)
	if err != nil {
		return err
	}
	if foreign {
		return s.askForeignHead(ctx, p, run, pr, head.HeadBranch, why)
	}
	if why != "" {
		return s.blockAnalysis(ctx, p, run, why)
	}
	if err := s.adoptHead(ctx, p, run, task, head.HeadBranch); err != nil {
		return err
	}
	run.Branch = head.HeadBranch
	if s.d.Hygiene != nil && s.d.Gates != nil {
		return s.hygieneHead(ctx, p, run, task, pr, head)
	}
	return s.scopeOrGate(ctx, p, run, task, pr, head)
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
		v.Red = res.Failed
		res.RedKey = s.redKey(ctx, p, run, v.PR, res)
		v.Cause = res.RedKey
		repeated, parked, err := s.repeatRed(ctx, p, run, v.PR, res)
		if err != nil {
			return err
		}
		if v.Repeat = repeated; parked {
			return s.redVerdict(ctx, p, run, v, res)
		}
		if err := s.redOrPark(ctx, p, run, v.PR, res, files, filesErr); err != nil {
			return err
		}
		if _, waits := s.slotWaits[run.TaskID]; waits || s.drainHeld[run.TaskID] != nil {
			return nil
		}
		return s.redVerdict(ctx, p, run, v, res)
	}
	if err := s.greenGate(ctx, p, run.TaskID, v.PR, res.Head); err != nil {
		return err
	}
	if asked, err := s.mockupGate(ctx, p, task, run, v.PR); asked || err != nil {
		return err
	}
	if res.Draft {
		return s.awaitGo(ctx, p, run, v, res, res.String()+"; "+DraftNote)
	}
	auto, note, ok := mergeRule(p, task, res.Verdict)
	if !ok {
		return s.blockAnalysis(ctx, p, run, ref+" "+res.String())
	}
	if auto && (IsReleaseBranch(p, run.Branch) || model.MilestoneRole(task) == model.LabelMilestoneRelease) {
		auto, note = false, ReleaseNote
	}
	if p.Merge.Policy == config.MergePolicyGo {
		if auto && filesErr != nil {
			return s.filesUnreadable(ctx, p, run, ref, filesErr)
		}
		delete(s.filesReads, run.TaskID)
		auto, note = goRule(p, auto, note, files)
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

// redVerdict records the red gate result res of v's PR as a gate_verdict with its reason and cause (SCENARIOS EA-3, RC-1).
func (s *Scheduler) redVerdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result) error {
	reason, err := gateReason(res.Cause)
	if err != nil {
		return err
	}
	v.State, v.Summary, v.At, v.Reason = model.VerdictRed, res.String(), s.d.Clock.Now(), reason
	detail, attrs, err := v.Record()
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	cause := model.ClassifyRed(reason, v.Red, v.Cause+"\n"+v.Summary)
	attrs[model.AttrRedCause] = string(cause)
	err = s.recordVerdict(ctx, p, run, v, detail, attrs)
	if err == nil {
		s.learnOnRed(ctx, p, cause)
	}
	return err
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
		if res.Cause == gate.CauseReview && s.descriptionChanged(ctx, p, run, pr) {
			delete(s.reviewed, run.TaskID)
			return s.review(ctx, p, run, pr, res.Head)
		}
		if done, err := s.acceptedOrArbiter(ctx, p, run, pr, res); done || err != nil {
			return err
		}
		if done, err := s.freshReviewTurn(ctx, p, cur, pr, res.Head, paused); done || err != nil {
			return err
		}
		if cur.Budget.ReviewNudges >= ReviewNudges {
			return s.nudgesSpent(ctx, p, run, pr, paused, cur.Budget.ReviewNudges)
		}
		if waits, err := s.awaitSlot(ctx, p, run); waits || err != nil {
			return err
		}
		hint := s.reviewHint(ctx, p, run, pr, res.Head, why) + s.descriptionSuffix(run.TaskID)
		key := reviewKey(res.Head, hint)
		if s.nudgedReview[run.ID].key == key {
			return s.repoll(ctx, p, run, pr, paused+"; review nudged on this head")
		}
		s.nudgedReview[run.ID] = reviewNudged{key: key}
		return s.nudgeRed(ctx, p, cur, prompt.NudgeReview, prompt.Vars{Hint: hint}, nil, func(b *model.Budget) { b.ReviewNudges++ })
	case gate.CauseConflict, gate.CauseCI, gate.CauseVerify, gate.CauseSeries, gate.CauseReserve, gate.CauseBehind,
		gate.CauseLearned, gate.CauseTimingFix:
	case gate.CauseOwner:
		s.bindReady(run.TaskID, res.Head)
		return s.blockAnalysis(ctx, p, run, why)
	case gate.CauseUnposted:
		return s.gateBroken(ctx, p, run, pr, strings.Join(res.Reasons, "; "))
	case gate.CauseOutage:
		return s.forgeOutage(ctx, p, run, pr, res)
	default:
		return s.blockAnalysis(ctx, p, run, why)
	}
	if err := s.sharedRed(ctx, p, cur, pr, res); err != nil {
		return err
	}
	if parked, err := s.parkOnHold(ctx, p, cur, pr, res); parked || err != nil {
		return err
	}
	name := prompt.NudgeFix
	if res.Cause == gate.CauseConflict {
		n, err := s.nudgesOf(ctx, run.TaskID, prompt.NudgeConflict)
		if err != nil {
			return err
		}
		if n >= ConflictNudges {
			stale, err := s.staleConflict(ctx, p, run, pr)
			if err != nil {
				return s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
			}
			if stale {
				return s.repoll(ctx, p, run, pr, paused+"; conflict not confirmed")
			}
		}
		name = prompt.NudgeConflict
	}
	if res.Cause == gate.CauseVerify {
		name = prompt.NudgeVerify
		why = s.verifyHint(run.TaskID, res, why)
	}
	if waits, err := s.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	handled, note, err := s.triageRed(ctx, p, cur, pr, res, why)
	if handled || err != nil {
		return err
	}
	why += note
	if handled, err := s.breakOrDiagnose(ctx, p, cur, pr, res, why); handled || err != nil {
		return err
	}
	b := cur.Budget
	b.FixRounds++
	reason, rollWhy := spentOrRaised(b, p.Budgets)
	if reason != "" {
		s.d.Stats.NudgeAvoided()
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunCounts(ctx, cur.ID, b)
		})
		if err != nil {
			return fmt.Errorf("sched: count the fix round of %s: %w", cur.ID, err)
		}
		return s.handOver(ctx, p, cur, reason, rollWhy, model.TaskPaused)
	}
	var logTail logReader
	if (name == prompt.NudgeFix || slices.Contains(res.Also, gate.CauseCI)) && s.d.FailLog != nil {
		logTail = func(ctx context.Context) failText { return s.failLog(ctx, p, run, pr) }
	}
	v := prompt.Vars{Hint: why, Review: s.alsoReview(ctx, p, run, pr, res)}
	if name == prompt.NudgeFix {
		v.RedCauses = s.redCauses(ctx, p)
		v.Memory = s.memory(ctx, p)
	}
	opts, err := s.effortOpts(ctx, p, cur)
	if err != nil {
		return err
	}
	return s.nudgeRed(ctx, p, cur, name, v, logTail, func(b *model.Budget) { b.FixRounds++ }, opts...)
}

// nudgeRed sends the run back to work and nudges it with the gate's reasons in v.Hint.
func (s *Scheduler) nudgeRed(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
	failLog logReader, count func(*model.Budget), opts ...nudgeOpt) error {
	if err := s.backToWork(ctx, p, run, v.Hint); err != nil {
		return err
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, name, v, failLog, count, append(opts, withGoneHandover())...)
}

// backToWork moves the run to working and its task to running (when it is not) with the loop state and arms the stall and timeout
// timers again.
func (s *Scheduler) backToWork(ctx context.Context, p config.Project, run model.Run, detail string) error {
	if err := s.endReviews(ctx, p, run.TaskID, ""); err != nil {
		return err
	}
	now := s.d.Clock.Now()
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, detail); err != nil {
			return err
		}
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil {
			return err
		}
		if task.State != model.TaskRunning {
			if err := tx.SetTaskState(ctx, run.TaskID, model.TaskRunning, detail); err != nil {
				return err
			}
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: send %s back to work: %w", run.TaskID, err)
	}
	return nil
}
