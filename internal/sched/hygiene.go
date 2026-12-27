package sched

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// HygieneFailedDetail leads the question of a PR whose title or branch could not be repaired.
const HygieneFailedDetail = "PR hygiene "

// hygieneKind names PR hygiene in the drain refusal log.
const hygieneKind = "pr_hygiene"

// PRHygiene repairs the title and the behind-base state of a reported PR head; *cmd/fanind's forges is the real
// one (SCENARIOS PH-1 to PH-4).
type PRHygiene interface {
	Tidy(ctx context.Context, p config.Project, task model.Task, head forge.PR) (hygiene.Report, error)
}

// hygieneHead repairs the head in the background before the scope check and the gate, so neither a review nor a
// nudge is spent on what Go fixes; a repair that fails asks the owner and never gates (SCENARIOS PH-4).
func (s *Scheduler) hygieneHead(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head forge.PR) error {
	ref := "#" + strconv.Itoa(pr)
	if err := s.refuseInDrain(ctx, p, run.TaskID, hygieneKind, ref); err != nil {
		return fmt.Errorf("sched: tidy the head of %s of %s: %w", ref, run.TaskID, err)
	}
	if waits, err := s.awaitTree(ctx, p, run, ref, TimerHeadRetry); waits || err != nil {
		return err
	}
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.headStep(ctx, log, p, run.TaskID, func(ctx context.Context) {
		rep, err := s.d.Hygiene.Tidy(ctx, OnTaskHost(p, task), task, head)
		s.noteTidied(ctx, p, run, head.HeadSHA, rep, err)
		outside := err != nil && s.mergedAfterFail(ctx, r, target)
		next := head
		if err == nil && rep.Changed() {
			next, err = r.PR(ctx, target.Repo, target.Number)
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.treeWaits, run.TaskID)
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			if outside {
				err = s.mergedOutsideHook(ctx, p, run, pr)
			} else if err == nil && rep.InUse != nil {
				err = s.treeInUse(ctx, p, run, ref, TimerHeadRetry, *rep.InUse)
			} else if err == nil {
				delete(s.hygieneDown, run.TaskID)
				if rep.Merged {
					s.madeMerge(run.TaskID, rep.Commit)
				}
				log.InfoContext(ctx, "sched: PR hygiene done", "pr", pr, "title", rep.Title, "merged", rep.Merged,
					"conflict", rep.Conflict)
				if s.heads.moving[run.TaskID] == head.HeadSHA {
					s.heads.moving[run.TaskID] = next.HeadSHA
				}
				err = s.tidied(ctx, p, run, task, pr, next, rep.Violations)
			} else if deferred, derr := s.deferForge(ctx, p, run, ref, err); deferred {
				err = derr
			} else if retried, rerr := s.retryHygieneOutage(ctx, p, run, ref, TimerHeadRetry, err); retried {
				err = rerr
			} else {
				err = s.askOwnerErr(ctx, p, run, model.StopGate, rerr, HygieneFailedDetail+ref+": "+rerr.Error())
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: tidy the head of %s of %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// tidied goes on with the repaired head: a broken PR rule sends the worker back on it, else the scope is checked.
func (s *Scheduler) tidied(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head forge.PR, violations []string) error {
	nudged, err := s.ruleNudge(ctx, p, run, violations)
	if err != nil {
		return err
	}
	if nudged {
		s.sentBackOn(run.TaskID, head.HeadSHA)
		return nil
	}
	return s.scopeOrGate(ctx, p, run, task, pr, head)
}

// RuleNudges is how many pr_title_pattern and commit_trailers nudges a task gets; a head still in violation after
// them is gated and CI judges it (SCENARIOS PH-12).
const RuleNudges = 3

// ruleNudge sends the worker back with the exact corrections of a broken PR rule instead of gating the head; it
// counts no fix round (SCENARIOS PH-10). It reports false when nothing is broken or the nudges are used up.
func (s *Scheduler) ruleNudge(ctx context.Context, p config.Project, run model.Run, violations []string) (bool, error) {
	if len(violations) == 0 {
		return false, nil
	}
	n, err := s.nudgesOf(ctx, run.TaskID, prompt.NudgeHygiene)
	if err != nil || n >= RuleNudges {
		return false, err
	}
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	hint := strings.Join(violations, " ")
	return true, s.nudgeRed(ctx, p, cur, prompt.NudgeHygiene, prompt.Vars{Hint: hint}, nil, nil)
}

// scopeOrGate posts the scope status when a Scopes is wired, then starts the gate from head.
func (s *Scheduler) scopeOrGate(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head forge.PR) error {
	if s.d.Scopes == nil {
		return s.startGate(ctx, p, run, pr, &head)
	}
	return s.scopeHead(ctx, p, run, task, pr, head)
}

// mergedAfterFail reports whether the forge shows the PR merged after a failed repair: the merge deleted the head
// branch the fetch wanted. An unreadable PR is no verdict, so the failure stands.
func (s *Scheduler) mergedAfterFail(ctx context.Context, r gate.Reader, target gate.Target) bool {
	pr, err := r.PR(ctx, target.Repo, target.Number)
	return err == nil && pr.State == forge.StateMerged
}

// mergedOutsideHook ends the task of a PR merged outside fanind through the merge path, so the record, the post-merge
// hook and the clean-up are the ones of fanind's own merge (SCENARIOS PH-8).
func (s *Scheduler) mergedOutsideHook(ctx context.Context, p config.Project, run model.Run, pr int) error {
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, run.TaskID, model.TaskGating, MergedOutsideDetail+strconv.Itoa(pr)); err != nil {
			return err
		}
		return tx.SetTaskPR(ctx, run.TaskID, pr)
	})
	if err != nil {
		return fmt.Errorf("sched: gate the outside merge of %s: %w", run.TaskID, err)
	}
	return s.beginMerge(ctx, mergeJob{p: p, run: run, pr: pr, shape: model.ShapePR, resume: resumeMerge, outside: true})
}
