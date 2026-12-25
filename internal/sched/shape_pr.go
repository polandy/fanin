package sched

import (
	"context"
	"fmt"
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

// finishPR ends or gates a running PR task by its reported result and asks about a block reported while it gates;
// other tasks are left alone.
func (s *GateControl) finishPR(ctx context.Context, p config.Project, ev model.Event) error {
	task, err := s.d.Store.Task(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", ev.TaskID, err)
	}
	if task.Shape != model.ShapePR {
		return nil
	}
	if task.State == model.TaskGating {
		return s.blockedReported(ctx, p, task.ID)
	}
	if task.State != model.TaskRunning && task.State != model.TaskNeedsOwner {
		return nil
	}
	run, retried, err := s.reportedRun(ctx, p, task, ev)
	if retried || err != nil {
		return err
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
	return s.host.blockAnalysis(ctx, p, run, model.StopOther, fmt.Sprintf("reported %s without a PR; a PR task ends with %s", res.Kind,
		model.ResultDonePR))
}

// checkHead pushes the commits the worker left unpushed, then reads the PR once, both in the background; headRead
// checks its head before the gate (SCENARIOS GH-14, GH-100).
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
		return s.host.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
	}
	push, err := s.host.reportPushOf(ctx, p, run)
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		var head forge.PR
		var err error
		pushed, pushErr := push(ctx)
		if pushErr == nil {
			head, err = r.PR(ctx, target.Repo, target.Number)
		}
		s.host.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.host.gone(ctx, run.TaskID) {
				return
			}
			err := s.headAnswered(ctx, p, run, pr, ref, headAnswer{pushed: pushed, pushErr: pushErr, head: head, err: err})
			if err != nil {
				s.host.fail(ctx, fmt.Errorf("sched: check the head of %s of %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// headAnswer is what the background half of checkHead brought back: the push, then the PR read (err).
type headAnswer struct {
	pushed  expectedHead
	pushErr error
	head    forge.PR
	err     error
}

// headAnswered takes the answer of checkHead on the loop: a refused push is tried again, any other failed push
// asks the owner, a failed read or a forge behind the pushed head reads again, any other head goes to headRead (SCENARIOS GH-100).
func (s *GateControl) headAnswered(ctx context.Context, p config.Project, run model.Run, pr int, ref string,
	a headAnswer) error {
	if a.pushErr != nil {
		if again, err := s.pushAgain(ctx, p, run, ref, a.pushed, a.pushErr); again || err != nil {
			return err
		}
		return s.unpushedLeft(ctx, p, run, ref, a.pushErr)
	}
	if a.pushed.sha != "" {
		s.expected[run.TaskID] = a.pushed
	}
	err := a.err
	if err == nil {
		err = s.behind(run, a.head)
	}
	if err != nil {
		return s.headUnreadable(ctx, p, run, ref, err)
	}
	delete(s.headReads, run.TaskID)
	return s.headRead(ctx, p, run, pr, a.head)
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
		return s.host.blockAnalysis(ctx, p, run, model.StopOther, why)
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
	if err := s.host.noteQuality(ctx, run.TaskID, res); err != nil {
		return err
	}
	if res.Verdict == gate.Red && res.Cause != gate.CauseOwner {
		return s.gatedRed(ctx, p, run, v, res, files, filesErr)
	}
	return s.host.settleGo(ctx, p, run, res, func(ctx context.Context) error {
		return s.gatedGreen(ctx, p, run, task, v, res, files, filesErr)
	})
}

// gatedGreen applies a green final gate answer of a PR task, or a red only the owner releases, once a go given for an
// earlier head is settled.
func (s *GateControl) gatedGreen(ctx context.Context, p config.Project, run model.Run, task model.Task,
	v model.GateVerdict, res gate.Result, files []string, filesErr error) error {
	ref := "#" + strconv.Itoa(v.PR)
	if res.Verdict == gate.Red {
		return s.needsGo(ctx, p, run, v, res)
	}
	if asked, err := s.blockedInGate(ctx, p, run.TaskID); asked || err != nil {
		return err
	}
	if err := s.greenGate(ctx, p, run.TaskID, v.PR); err != nil {
		return err
	}
	if asked, err := s.host.mockupGate(ctx, p, task, run, v.PR); asked || err != nil {
		return err
	}
	if res.Draft {
		return s.awaitGo(ctx, p, run, v, res, model.StopOther, res.String()+"; "+DraftNote)
	}
	auto, note, ok := mergeRule(p, task, res.Verdict)
	if !ok {
		return s.host.blockAnalysis(ctx, p, run, model.StopOther, ref+" "+res.String())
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
	return s.mergeOrReady(ctx, p, run, v, res, auto, note)
}

// mergeOrReady records the green answer res as v: it starts the merge when auto, else the PR waits for the go; note
// says why.
func (s *GateControl) mergeOrReady(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result, auto bool, note string) error {
	if auto {
		v.Summary = res.String() + " (" + note + ")"
		if err := s.host.verdict(ctx, p, run, v); err != nil {
			return err
		}
		s.host.bindReady(run.TaskID, res.Head)
		return s.host.startMerge(ctx, p, run.TaskID, false)
	}
	if err := s.dropUngivenGo(ctx, run.TaskID, res.Head); err != nil {
		return err
	}
	v.Summary = res.String() + "; " + note
	return s.host.askCurrent(ctx, p, run, v.PR, res.Head, func(ctx context.Context) error {
		s.host.bindReady(run.TaskID, res.Head)
		return s.host.ready(ctx, p, run, v)
	})
}

// dropUngivenGo ends the standing go of task id when the owner gave none for head nor any since the last verdict, or
// the merge line has it approved for another head: a merge that started on its own is no go for a PR that now needs one (SCENARIOS MG-40).
func (s *GateControl) dropUngivenGo(ctx context.Context, id model.TaskID, head string) error {
	if !s.host.goAgains()[id] || s.host.standingGo(id, head) {
		return nil
	}
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the go of %s: %w", id, err)
	}
	other, err := s.host.approvedOther(ctx, id, head)
	if err != nil {
		return err
	}
	if other || f.GoSeq <= f.VerdictSeq {
		delete(s.host.goAgains(), id)
	}
	return nil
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
	case gate.CauseNoVerify:
		if s.host.verifySettling(run.TaskID, res) {
			return s.host.awaitVerifyStatus(ctx, p, run, pr, res)
		}
		return s.host.blockAnalysis(ctx, p, run, model.StopOther, why)
	case gate.CauseOwner:
		s.host.bindReady(run.TaskID, res.Head)
		return s.host.blockAnalysis(ctx, p, run, model.StopOther, why)
	case gate.CauseClash:
		return s.host.clashRed(ctx, p, cur, pr, res)
	case gate.CauseUnposted:
		return s.gateBroken(ctx, p, run, pr, strings.Join(res.Reasons, "; "))
	case gate.CauseOutage:
		return s.host.forgeOutage(ctx, p, run, pr, res)
	default:
		return s.host.blockAnalysis(ctx, p, run, model.StopOther, why)
	}
	return s.fixRed(ctx, p, run, cur, pr, res, redWhy{why: why, paused: paused})
}

// nudgeRed sends the run back to work and nudges it with the gate's reasons in v.Hint; after a cold wait it hands
// the run over with the nudge instead (SCENARIOS AW-64).
func (s *GateControl) nudgeRed(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
	failLog logReader, count func(*model.Budget), opts ...nudgeOpt) error {
	if cold, err := s.host.coldWake(ctx, p, run); err != nil || cold {
		if err != nil {
			return err
		}
		if err := s.endReviews(ctx, p, run.TaskID, ""); err != nil {
			return err
		}
		return s.host.coldHandover(ctx, p, run, name, v, failLog != nil, count)
	}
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
		cur, err := tx.Run(ctx, run.ID)
		if err != nil {
			return err
		}
		// A run on a head it did not push works on through the gate (GH-105).
		if cur.State != model.RunWorking {
			if err := tx.SetRunState(ctx, run.ID, model.RunWorking, detail); err != nil {
				return err
			}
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
