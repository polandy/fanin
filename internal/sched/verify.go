package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

// The log lines that end a verify run (SCENARIOS VF-30) and its cap.
const (
	// VerifyPosted is logged when fanin's verify of a PR head ended with a verdict.
	VerifyPosted = "sched: fanin verify ended with a verdict"
	// VerifyFailed is logged when fanin's verify of a PR head fails to run; the next gate tick runs it again.
	VerifyFailed = "sched: fanin verify failed, the next gate tick runs it again"
	// VerifyCapped is logged when the VerifyAttempts-th verify run on one head fails; the owner gets the task.
	VerifyCapped = "sched: fanin verify failed on every attempt, the owner gets the task"
	// VerifySkillBroken is logged when a verify run ended skill_broken: a maintenance task is queued, the owner asked.
	VerifySkillBroken = "sched: the verify skill is broken, the owner is asked"
	// VerifyDenied is logged when a verify run was refused a call: fanin's config, not the skill; the owner is asked.
	VerifyDenied = "sched: fanin verify was refused a call by its permissions, the owner is asked"
	// VerifyBusy is logged when a verify run found the project's verify lock held: no result; the task waits for it.
	VerifyBusy = "sched: fanin verify found the project's verify lock held, it runs once the lock is free"
	// VerifyStale is logged when a verify run found its evidence directory used: a fanin fault, counted nowhere.
	VerifyStale = "sched: fanin verify found a used evidence directory, a fanin fault; the next gate tick runs it again"
	// VerifyAwaitsStatus is logged when the gate reads no verify status for a head fanin verified: the status is on
	// its way, the gate reads again (SCENARIOS VF-60).
	VerifyAwaitsStatus = "sched: fanin verify ended, its status is not on the head yet; the gate reads again"
	// VerifyAttempts caps the failed verify runs on one head; the last one hands the task to the owner.
	VerifyAttempts = 3
	// verifyMaintainTitle is the title of the task that repairs a verify skill; the skill and the feature follow.
	verifyMaintainTitle = "fix(verify): repair the %s skill: feature %s"
	// verifyUnknownFeature names the feature of a broken run that was given none.
	verifyUnknownFeature = "(none)"
	// verifySkillGlob is the allowed_paths glob of a verify skill's maintenance task, under the skill's directory.
	verifySkillGlob = ".claude/skills/%s/**"
)

// PRVerifier runs the project's verify skill on head, the head of PR pr the gate read, and posts fanin/verify from
// its verdict. It returns the head it verified, the verdict, the reasons and where the evidence is (SCENARIOS VF-11);
// a run that could not end is an error, never a verdict.
type PRVerifier interface {
	Verify(ctx context.Context, p config.Project, run model.Run, pr int, head string) (VerifyOutcome, error)
}

// VerifyOutcome is a verify run that ended with a verdict.
type VerifyOutcome struct {
	Head    string
	Verdict verify.Verdict
	Reasons []string
	// Features are the features the run was given.
	Features []string
	// Evidence is where the run's evidence is, for the worker's nudge; empty for none.
	Evidence string
}

// verifyFails counts the failed verify runs on one head of a task.
type verifyFails struct {
	head string
	n    int
}

// verifiable reports whether res is a head without a verify status that fanin has not verified yet.
func (s *Scheduler) verifiable(id model.TaskID, res gate.Result) bool {
	return s.d.Verifier != nil && res.Verdict == gate.Red && res.Cause == gate.CauseNoVerify &&
		s.verified[id] != res.Head
}

// verifySettling reports whether res is a head fanin's verify ended on whose status the forge does not show yet: a
// wait, not a refusal (SCENARIOS VF-60).
func (s *Scheduler) verifySettling(id model.TaskID, res gate.Result) bool {
	return res.Verdict == gate.Red && res.Cause == gate.CauseNoVerify && res.Head != "" && s.verified[id] == res.Head
}

// awaitVerifyStatus parks the gate until the verify status of res's head is readable: it reads again after
// gate.RetryInterval, and the owner is asked nothing (SCENARIOS VF-60).
func (s *Scheduler) awaitVerifyStatus(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) error {
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, VerifyAwaitsStatus, "pr", pr, "head", res.Head)
	return s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.RetryInterval))
}

// verify runs fanin's verify of head in the background under a lease, outside the worker slots, one per task at a
// time. A verdict gates the PR again at once, a failed run after gate.RetryInterval; the VerifyAttempts-th failed
// run on one head asks the owner. A run that outlives its lease counts as failed (SCENARIOS VF-30, WD-9).
func (s *Scheduler) verify(ctx context.Context, p config.Project, run model.Run, pr int, head string) error {
	if running, err := s.hasLease(ctx, run.TaskID, model.LeaseVerify); err != nil || running {
		return err
	}
	if deferred, err := s.quotaDefersAgent(ctx, p, run.TaskID); err != nil || deferred {
		return err
	}
	if err := s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.RetryInterval)); err != nil {
		return err
	}
	l, actx, err := s.takeLease(ctx, p, run.TaskID, model.LeaseVerify, head, func(ctx context.Context) error {
		task, err := s.d.Store.Task(ctx, run.TaskID)
		if err != nil {
			return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
		}
		if task.State.Terminal() {
			return nil
		}
		return s.verifyFailed(ctx, p, run, pr, head, ErrLeaseExpired)
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: fanin verify started", "pr", pr, "head", head)
	lctx := ctx
	s.goCounted(actx, log, func(ctx context.Context) {
		out, err := s.d.Verifier.Verify(ctx, p, run, pr, head)
		// The loop ctx, not the lease's: a cancelled run still hands its lease back.
		s.post(lctx, func(ctx context.Context) {
			if ctx.Err() != nil {
				return
			}
			ended := s.endLease(ctx, l)
			if !errors.Is(err, verify.ErrRunBusy) {
				s.wakeVerifyWaits(ctx, p, run.TaskID)
			}
			if !ended || s.gone(ctx, run.TaskID) {
				return
			}
			if err != nil {
				err = s.verifyFailed(ctx, p, run, pr, head, err)
			} else {
				err = s.verifyEnded(ctx, p, run, pr, out)
			}
			if err != nil {
				s.keepGateWait(run.TaskID)
				s.fail(ctx, err)
			}
		})
	})
	return nil
}

// verifyEnded keeps the verdict of a run and gates the PR again; a broken skill queues its maintenance task and
// asks the owner instead, and nudges nobody.
func (s *Scheduler) verifyEnded(ctx context.Context, p config.Project, run model.Run, pr int, out VerifyOutcome) error {
	delete(s.verifyFails, run.TaskID)
	delete(s.verifyWaits, run.TaskID)
	delete(s.agentDown, run.TaskID)
	s.verified[run.TaskID] = out.Head
	s.verifyOut[run.TaskID] = out
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, VerifyPosted, "pr", pr, "head", out.Head,
		"verdict", out.Verdict)
	if out.Verdict == verify.VerdictSkillBroken {
		return s.skillBroken(ctx, p, run, pr, out)
	}
	return s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now())
}

// verifyFailed counts a failed verify run on head: the gate retries it after gate.RetryInterval, and the
// VerifyAttempts-th failure on one head asks the owner instead (SCENARIOS VF-30); a permission denial asks at once
// (VF-46). A run that judged no head is no attempt (verifyNoResult).
func (s *Scheduler) verifyFailed(ctx context.Context, p config.Project, run model.Run, pr int, head string,
	cause error) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if !forgeOutage(cause) {
		delete(s.agentDown, run.TaskID)
	}
	if verifyNoResult(cause) {
		return s.verifyDeferred(ctx, p, run, pr, head, cause)
	}
	if deferred, err := s.deferForge(ctx, p, run, "#"+strconv.Itoa(pr), cause); err != nil || deferred {
		delete(s.verifyWaits, run.TaskID)
		return err
	}
	if forgeOutage(cause) {
		delete(s.verifyWaits, run.TaskID)
		return s.verifyOutage(ctx, p, run, head, cause)
	}
	if limited, err := s.quotaAgent(ctx, p, run, cause); err != nil || limited {
		return err
	}
	delete(s.verifyWaits, run.TaskID)
	if errors.Is(cause, verify.ErrPermissionDenied) {
		delete(s.verifyFails, run.TaskID)
		log.ErrorContext(ctx, VerifyDenied, "pr", pr, "head", head, "err", cause)
		return s.gateBroken(ctx, p, run, pr, fmt.Sprintf("fanin config error: fanin's verify run of head %s was refused "+
			"a call it needs, so no retry helps: %v", head, cause))
	}
	f := s.verifyFails[run.TaskID]
	if f.head != head {
		f = verifyFails{head: head}
	}
	f.n++
	if f.n < VerifyAttempts {
		log.ErrorContext(ctx, VerifyFailed, "pr", pr, "head", head, "attempt", f.n, "err", cause)
		s.verifyFails[run.TaskID] = f
		return s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.RetryInterval))
	}
	log.ErrorContext(ctx, VerifyCapped, "pr", pr, "head", head, "attempt", f.n, "err", cause)
	delete(s.verifyFails, run.TaskID)
	return s.gateBroken(ctx, p, run, pr, fmt.Sprintf("fanin verify of head %s failed %d of %d times; verify it "+
		"by hand or post %s on the head: %v", head, f.n, VerifyAttempts, gate.VerifyContext, cause))
}

// verifyNoResult reports whether cause ended a verify run before it judged the head: fanin's own state, never a
// verify outcome, so it counts toward no VerifyAttempts and sets no hold (SCENARIOS VF-50, VF-51).
func verifyNoResult(cause error) bool {
	return errors.Is(cause, verify.ErrRunBusy) || errors.Is(cause, verify.ErrStale)
}

// verifyDeferred parks a verify run that judged no head: a held project lock waits for the project's running verify to
// end, the gate_retry armed before the run being the fallback for a lock held outside this scheduler (SCENARIOS VF-51);
// a used evidence directory is fanin's fault and the gate runs it again after gate.RetryInterval (SCENARIOS VF-50).
func (s *Scheduler) verifyDeferred(ctx context.Context, p config.Project, run model.Run, pr int, head string,
	cause error) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if errors.Is(cause, verify.ErrRunBusy) {
		log.InfoContext(ctx, VerifyBusy, "pr", pr, "head", head, "err", cause)
		s.verifyWaits[run.TaskID] = p.Name
		return nil
	}
	delete(s.verifyWaits, run.TaskID)
	log.ErrorContext(ctx, VerifyStale, "pr", pr, "head", head, "err", cause)
	return s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.RetryInterval))
}

// wakeVerifyWaits re-gates at once every task of p whose verify waits for the project's verify lock, which the run of
// task done just gave back.
func (s *Scheduler) wakeVerifyWaits(ctx context.Context, p config.Project, done model.TaskID) {
	var ids []model.TaskID
	for id, project := range s.verifyWaits {
		if project == p.Name && id != done {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		delete(s.verifyWaits, id)
		if err := s.armRegate(ctx, p, id, s.d.Clock.Now()); err != nil {
			s.fail(ctx, err)
			return
		}
	}
}

// skillBroken queues the one maintenance task of a verify skill that failed, not the head, and asks the owner; the
// worker is not nudged (SCENARIOS VF-12).
func (s *Scheduler) skillBroken(ctx context.Context, p config.Project, run model.Run, pr int, out VerifyOutcome) error {
	skill := ""
	if p.VerifyRun != nil {
		skill = p.VerifyRun.Skill
	}
	feature := verifyUnknownFeature
	if len(out.Features) > 0 {
		feature = strings.Join(out.Features, ", ")
	}
	title := fmt.Sprintf(verifyMaintainTitle, skill, feature)
	why := strings.Join(out.Reasons, "; ")
	s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, VerifySkillBroken, "pr", pr, "head", out.Head,
		"skill", skill, "feature", feature)
	return s.askOwnerWith(ctx, p, run, model.StopOther, func(ctx context.Context, tx *store.Tx) (string, error) {
		tasks, err := tx.ProjectTasks(ctx, p.Name)
		if err != nil {
			return "", err
		}
		queued := slices.ContainsFunc(tasks, func(t model.Task) bool {
			return !t.State.Terminal() && slices.Contains(t.Labels, model.LabelVerifyMaintain)
		})
		note := "a maintenance task of the skill is already open"
		if !queued {
			id, err := tx.NextTaskID(ctx, p.Name)
			if err != nil {
				return "", err
			}
			text := fmt.Sprintf("%s\n\nThe verify run of PR #%d (task %s, head %s) ended skill_broken: the skill failed, "+
				"not the head. Reasons: %s. Evidence: %s. Repair the skill so the feature runs again.\n\n%s", title, pr,
				run.TaskID, out.Head, why, out.Evidence, featuremap.Rules())
			err = tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: title,
				Prompt: text, OwnerTask: true, Labels: []string{model.LabelVerifyMaintain},
				AllowedPaths: []string{fmt.Sprintf(verifySkillGlob, skill)}})
			if err != nil {
				return "", err
			}
			note = "maintenance task " + string(id) + " queued"
		}
		return fmt.Sprintf("%s#%d: the verify skill %s is broken on %s, not the head: %s; %s", GateErrorDetail, pr,
			skill, feature, why, note), nil
	})
}

// Where a verify nudge says the evidence is: beside the worker, or on the control host for a worker on another host.
const (
	verifyEvidenceHere    = "; evidence: "
	verifyEvidenceControl = "; evidence on the control host: "
)

// verifyHint is the nudge text of a failed verify: the gate's reason, the findings of the run and where its evidence
// is. The verify run of p's task ran on the control host, so a worker elsewhere is told that the path is there (VF-61).
func (s *Scheduler) verifyHint(p config.Project, id model.TaskID, res gate.Result, why string) string {
	out, ok := s.verifyOut[id]
	if !ok || out.Head != res.Head {
		return why
	}
	hint := why
	if len(out.Reasons) > 0 {
		hint += "; findings: " + strings.Join(out.Reasons, "; ")
	}
	if out.Evidence == "" {
		return hint
	}
	if isRemote(p) {
		return hint + verifyEvidenceControl + out.Evidence
	}
	return hint + verifyEvidenceHere + out.Evidence
}
