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
func (s *GateControl) finishPR(ctx context.Context, p config.Project, ev model.Event) error {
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
		if ok, err := s.host.takeLatePR(ctx, p, task, run, ev); err != nil || !ok {
			return err
		}
	}
	res := *run.Result
	switch res.Kind {
	case model.ResultDonePR:
		return s.host.clashHold(ctx, p, task, run, res.PR, func(cur model.Run) error { return s.checkHead(ctx, p, cur, res.PR) })
	case model.ResultCommitted:
		return s.host.committed(ctx, p, task, run, res)
	case model.ResultIssue:
		return s.host.closeAnalysis(ctx, p, run, AnalysisIssueDetail+issueRef(res))
	case model.ResultNothing:
		if err := s.host.flagOffTopicNothing(ctx, p, task, run, res.Text); err != nil {
			return err
		}
		return s.host.nothingReported(ctx, p, run, res.Text)
	case model.ResultBlocked:
		return s.host.blocked(ctx, p, task, run, res)
	case model.ResultPushed:
		if s.host.opensBranch(p) {
			return s.host.openPushed(ctx, p, task, run, res)
		}
		if task.PR > 0 {
			return s.host.clashHold(ctx, p, task, run, task.PR, func(cur model.Run) error { return s.host.pushedReport(ctx, p, task, cur) })
		}
		return s.host.pushedReport(ctx, p, task, run)
	}
	return s.host.blockAnalysis(ctx, p, run, fmt.Sprintf("reported %s without a PR; a PR task ends with %s", res.Kind,
		model.ResultDonePR))
}

// checkHead reads the PR once in the background; headRead checks its head before the gate (SCENARIOS GH-14).
func (s *GateControl) checkHead(ctx context.Context, p config.Project, run model.Run, pr int) error {
	if s.d.Gates == nil {
		return s.host.startGate(ctx, p, run, pr, nil)
	}
	if held, err := s.host.rateHeld(ctx, p, run, TimerHeadRetry); held || err != nil {
		return err
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.host.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		head, err := r.PR(ctx, target.Repo, target.Number)
		s.host.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.host.gone(ctx, run.TaskID) {
				return
			}
			if err == nil {
				delete(s.headReads, run.TaskID)
				err = s.headRead(ctx, p, run, pr, head)
			} else {
				err = s.headUnreadable(ctx, p, run, ref, err)
			}
			if err != nil {
				s.host.fail(ctx, fmt.Errorf("sched: check the head of %s of %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// headRead blocks a PR whose head is the base or another task's; else the run adopts the
// head and the gate starts from this read.
func (s *GateControl) headRead(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil || task.State != model.TaskRunning {
		return err
	}
	why, foreign, err := s.host.headClaim(ctx, p, run, task, pr, head.HeadBranch)
	if err != nil {
		return err
	}
	if foreign {
		return s.host.askForeignHead(ctx, p, run, pr, head.HeadBranch, why)
	}
	if why != "" {
		return s.host.blockAnalysis(ctx, p, run, why)
	}
	if err := s.host.adoptHead(ctx, p, run, task, head.HeadBranch); err != nil {
		return err
	}
	run.Branch = head.HeadBranch
	if s.d.Hygiene != nil && s.d.Gates != nil {
		return s.host.hygieneHead(ctx, p, run, task, pr, head)
	}
	return s.host.scopeOrGate(ctx, p, run, task, pr, head)
}

// gatedPR applies a final gate answer res of a PR task: green merges or waits for the go, red nudges or stops. v is
// the green verdict record of res; files and filesErr are the PR's changed files when needsFiles asked for them.
func (s *GateControl) gatedPR(ctx context.Context, p config.Project, run model.Run, task model.Task,
	v model.GateVerdict, res gate.Result, files []string, filesErr error) error {
	ref := "#" + strconv.Itoa(v.PR)
	if err := s.host.noteQuality(ctx, run.TaskID, res); err != nil {
		return err
	}
	if res.Verdict == gate.Red && res.Cause == gate.CauseOwner {
		return s.needsGo(ctx, p, run, v, res)
	}
	if res.Verdict == gate.Red {
		return s.gatedRed(ctx, p, run, v, res, files, filesErr)
	}
	if err := s.greenGate(ctx, p, run.TaskID, v.PR, res.Head); err != nil {
		return err
	}
	if asked, err := s.host.mockupGate(ctx, p, task, run, v.PR); asked || err != nil {
		return err
	}
	if res.Draft {
		return s.awaitGo(ctx, p, run, v, res, res.String()+"; "+DraftNote)
	}
	auto, note, ok := mergeRule(p, task, res.Verdict)
	if !ok {
		return s.host.blockAnalysis(ctx, p, run, ref+" "+res.String())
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
		if err := s.host.verdict(ctx, p, run, v); err != nil {
			return err
		}
		return s.host.startMerge(ctx, p, run.TaskID, false)
	}
	v.Summary = res.String() + "; " + note
	return s.host.ready(ctx, p, run, v)
}

// gatedRed applies a red final gate answer res of a PR task: it records the red verdict unless a slot or drain
// wait holds the worker round.
func (s *GateControl) gatedRed(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result, files []string, filesErr error) error {
	v.Red = res.Failed
	res.RedKey = s.host.redKey(ctx, p, run, v.PR, res)
	v.Cause = res.RedKey
	repeated, parked, err := s.host.repeatRed(ctx, p, run, v.PR, res)
	if err != nil {
		return err
	}
	if v.Repeat = repeated; parked {
		return s.host.redVerdict(ctx, p, run, v, res)
	}
	if err := s.host.redOrPark(ctx, p, run, v.PR, res, files, filesErr); err != nil {
		return err
	}
	if _, waits := s.host.slotWaiting()[run.TaskID]; waits || s.host.drainHeldWaits()[run.TaskID] != nil {
		return nil
	}
	return s.host.redVerdict(ctx, p, run, v, res)
}

// redPR sends the worker back with a fix, conflict or review nudge while its budget lasts; a closed PR or a gate
// that timed out goes to the owner (SCENARIOS GH-9, GH-10, CF-1, CF-2).
func (s *GateControl) redPR(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error {
	ref := "#" + strconv.Itoa(pr)
	why := ref + " " + res.String()
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	paused := PausedDetail + run.Worker.Agent + ": " + why
	switch res.Cause {
	case gate.CauseClosed:
		return s.host.closedPR(ctx, p, run, pr, why)
	case gate.CauseReview, gate.CauseNoReview:
		return s.reviewRed(ctx, p, run, cur, pr, res, redWhy{why: why, paused: paused})
	case gate.CauseConflict, gate.CauseCI, gate.CauseVerify, gate.CauseSeries, gate.CauseReserve, gate.CauseBehind,
		gate.CauseLearned, gate.CauseTimingFix:
	case gate.CauseOwner:
		s.host.bindReady(run.TaskID, res.Head)
		return s.host.blockAnalysis(ctx, p, run, why)
	case gate.CauseClash:
		return s.host.clashRed(ctx, p, cur, pr, res)
	case gate.CauseUnposted:
		return s.gateBroken(ctx, p, run, pr, strings.Join(res.Reasons, "; "))
	case gate.CauseOutage:
		return s.host.forgeOutage(ctx, p, run, pr, res)
	default:
		return s.host.blockAnalysis(ctx, p, run, why)
	}
	return s.fixRed(ctx, p, run, cur, pr, res, redWhy{why: why, paused: paused})
}

// redWhy is the reason text of a red gate and the detail of a task it pauses.
type redWhy struct {
	why, paused string
}

// reviewRed sends the worker back with a review nudge while its budget lasts: a changed description is reviewed
// again, an accepted or arbitrated red waits, a nudge on the same head and hint is not sent twice.
func (s *GateControl) reviewRed(ctx context.Context, p config.Project, run, cur model.Run, pr int, res gate.Result,
	w redWhy) error {
	why, paused := w.why, w.paused
	if res.Cause == gate.CauseReview && s.descriptionChanged(ctx, p, run, pr) {
		delete(s.reviewed, run.TaskID)
		return s.review(ctx, p, run, pr, res.Head)
	}
	if done, err := s.acceptedOrArbiter(ctx, p, run, pr, res); done || err != nil {
		return err
	}
	if done, err := s.host.freshReviewTurn(ctx, p, cur, pr, res.Head, paused); done || err != nil {
		return err
	}
	if cur.Budget.ReviewNudges >= ReviewNudges {
		return s.nudgesSpent(ctx, p, run, pr, paused, cur.Budget.ReviewNudges)
	}
	if waits, err := s.host.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	hint := s.host.reviewHint(ctx, p, run, pr, res.Head, why) + s.descriptionSuffix(run.TaskID)
	key := reviewKey(res.Head, hint)
	if s.nudgedReview[run.ID].key == key {
		return s.repoll(ctx, p, run, pr, paused+"; review nudged on this head")
	}
	s.nudgedReview[run.ID] = reviewNudged{key: key}
	return s.nudgeRed(ctx, p, cur, prompt.NudgeReview, prompt.Vars{Hint: hint}, nil, func(b *model.Budget) { b.ReviewNudges++ })
}

// fixRed sends the worker back with a fix, conflict or verify nudge unless a hold parks it, a spent conflict
// ladder finds the conflict stale, triage handles it or its fix rounds are spent.
func (s *GateControl) fixRed(ctx context.Context, p config.Project, run, cur model.Run, pr int, res gate.Result,
	w redWhy) error {
	why := w.why
	if parked, err := s.parkedRed(ctx, p, cur, pr, res); parked || err != nil {
		return err
	}
	name := prompt.NudgeFix
	if res.Cause == gate.CauseConflict {
		if done, err := s.conflictSpent(ctx, p, run, pr, w.paused); done || err != nil {
			return err
		}
		name = prompt.NudgeConflict
	}
	if res.Cause == gate.CauseVerify {
		name = prompt.NudgeVerify
		why = s.host.verifyHint(run.TaskID, res, why)
	}
	if waits, err := s.host.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	handled, note, err := s.host.triageRed(ctx, p, cur, pr, res, why)
	if handled || err != nil {
		return err
	}
	why += note
	if handled, err := s.host.breakOrDiagnose(ctx, p, cur, pr, res, why); handled || err != nil {
		return err
	}
	if handled, err := s.fixRoundsSpent(ctx, p, cur); handled || err != nil {
		return err
	}
	var logTail logReader
	if (name == prompt.NudgeFix || slices.Contains(res.Also, gate.CauseCI)) && s.d.FailLog != nil {
		logTail = func(ctx context.Context) failText { return s.host.failLog(ctx, p, run, pr) }
	}
	v := prompt.Vars{Hint: why, Review: s.host.alsoReview(ctx, p, run, pr, res)}
	if name == prompt.NudgeFix {
		v.RedCauses = s.host.redCauses(ctx, p)
		v.Memory = s.host.memory(ctx, p)
	}
	opts, err := s.host.effortOpts(ctx, p, cur)
	if err != nil {
		return err
	}
	return s.nudgeRed(ctx, p, cur, name, v, logTail, func(b *model.Budget) { b.FixRounds++ }, opts...)
}

// parkedRed parks a CI or verify red on a reserved number wait, records a shared red and parks the run on a hold;
// parked is true when the run waits instead of a nudge.
func (s *GateControl) parkedRed(ctx context.Context, p config.Project, cur model.Run, pr int, res gate.Result) (bool,
	error) {
	if res.Cause == gate.CauseCI || res.Cause == gate.CauseVerify {
		if parked, err := s.host.parkRedOnReserve(ctx, p, cur); parked || err != nil {
			return true, err
		}
	}
	if err := s.host.sharedRed(ctx, p, cur, pr, res); err != nil {
		return true, err
	}
	return s.host.parkOnHold(ctx, p, cur, pr, res)
}

// conflictSpent handles a conflict red whose ConflictNudges are spent: a conflict the forge no longer confirms
// re-polls, an unreadable check asks the owner; done is false while the ladder lasts or the conflict stands.
func (s *GateControl) conflictSpent(ctx context.Context, p config.Project, run model.Run, pr int,
	paused string) (bool, error) {
	n, err := s.nudgesOf(ctx, run.TaskID, prompt.NudgeConflict)
	if err != nil {
		return true, err
	}
	if n < ConflictNudges {
		return false, nil
	}
	stale, err := s.staleConflict(ctx, p, run, pr)
	if err != nil {
		ref := "#" + strconv.Itoa(pr)
		return true, s.host.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
	}
	if stale {
		return true, s.repoll(ctx, p, run, pr, paused+"; conflict not confirmed")
	}
	return false, nil
}

// fixRoundsSpent counts the fix round of cur; when the round spends or raises a budget the run is handed over
// instead of nudged, and handled is true.
func (s *GateControl) fixRoundsSpent(ctx context.Context, p config.Project, cur model.Run) (bool, error) {
	b := cur.Budget
	b.FixRounds++
	reason, rollWhy := spentOrRaised(b, p.Budgets)
	if reason == "" {
		return false, nil
	}
	s.d.Stats.NudgeAvoided()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunCounts(ctx, cur.ID, b)
	})
	if err != nil {
		return true, fmt.Errorf("sched: count the fix round of %s: %w", cur.ID, err)
	}
	return true, s.host.handOver(ctx, p, cur, reason, rollWhy, model.TaskPaused)
}

// nudgeRed sends the run back to work and nudges it with the gate's reasons in v.Hint.
func (s *GateControl) nudgeRed(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
	failLog logReader, count func(*model.Budget), opts ...nudgeOpt) error {
	if err := s.backToWork(ctx, p, run, v.Hint); err != nil {
		return err
	}
	run.State = model.RunWorking
	return s.host.nudgeWith(ctx, p, run, name, v, failLog, count, append(opts, withGoneHandover())...)
}

// backToWork moves the run to working and its task to running (when it is not) with the loop state and arms the stall and timeout
// timers again.
func (s *GateControl) backToWork(ctx context.Context, p config.Project, run model.Run, detail string) error {
	if err := s.endReviews(ctx, p, run.TaskID, ""); err != nil {
		return err
	}
	now := s.d.Clock.Now()
	err := s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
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
