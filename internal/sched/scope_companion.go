package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// BaseFileReader reads a file of the project's base branch; an optional part of a BranchWork (SCENARIOS SC-38).
type BaseFileReader interface {
	// BaseFile returns the content of path on origin's base in p's checkout, on p's host.
	BaseFile(ctx context.Context, p config.Project, path string) ([]byte, error)
}

// BaseFile reads path of origin's base from p's checkout, on p's host.
func (g GitBranchWork) BaseFile(ctx context.Context, p config.Project, path string) ([]byte, error) {
	res, err := RunnerOn(g.Runner, p).Run(ctx, runtime.Cmd{Timeout: runtime.GitTimeout,
		Argv: []string{gitBin, "-C", p.Path, "show", "origin/" + p.Base + ":" + path}})
	if err != nil {
		return nil, fmt.Errorf("sched: read %s on origin/%s in %s: %w", path, p.Base, p.Path, err)
	}
	return res.Stdout, nil
}

// errNoBaseReader is a project with an owner-path list on a scheduler that cannot read base files.
var errNoBaseReader = errors.New("sched: no reader for the owner-path list of the base branch")

// companionFacts reads the base files and the owner-path list the companion pass decides on, off the loop.
func companionFacts(ctx context.Context, clashes ClashChecks, branches BranchWork, p config.Project) (
	*scope.CompanionFacts, error) {
	c := &scope.CompanionFacts{}
	for _, r := range p.ScopeCompanions {
		c.Rules = append(c.Rules, scope.CompanionRule(r))
	}
	var err error
	if c.BaseFiles, err = clashes.BaseFiles(ctx, p); err != nil {
		return nil, err
	}
	name := p.Gate.OwnerPathsFile
	if name == "" {
		return c, nil
	}
	br, ok := branches.(BaseFileReader)
	if !ok {
		return nil, errNoBaseReader
	}
	body, err := br.BaseFile(ctx, p, name)
	if err != nil {
		return nil, err
	}
	globs, err := gate.ParseOwnerPaths(body)
	if err != nil {
		return nil, fmt.Errorf("sched: owner path list %s on %s: %w", name, p.Base, err)
	}
	c.OwnerPaths = append(slices.Clone(globs), name)
	return c, nil
}

// startCompanions reads the companion facts off the loop and weighs the widening again with them, before any
// replacement: done gets the result. Facts that cannot be read refuse it (SCENARIOS SC-37, SC-38).
func (s *Scheduler) startCompanions(ctx context.Context, p config.Project, run model.Run, w widening) {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.headStep(ctx, log, p, run.TaskID, func(ctx context.Context) {
		var facts *scope.CompanionFacts
		at, ferr := s.d.onHostOf(ctx, p, run.TaskID)
		if ferr == nil {
			facts, ferr = companionFacts(ctx, s.d.Clashes, s.d.Branches, at)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil {
				return
			}
			if err := s.weighCompanions(ctx, p, run, w, facts, ferr); err != nil {
				s.fail(ctx, err)
			}
		})
	})
}

// weighCompanions is the loop part of startCompanions; a run that ended or a question answered meanwhile drops it.
// With unreadable facts only the rule without companions can still pass: the scope or its holders may have changed.
func (s *Scheduler) weighCompanions(ctx context.Context, p config.Project, run model.Run, w widening,
	facts *scope.CompanionFacts, ferr error) error {
	if gone, err := s.widenGone(ctx, run, w.question); err != nil || gone {
		return err
	}
	if ferr != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx,
			"sched: companion facts unreadable; weighing without companions", "paths", w.files, "err", ferr)
		facts = nil
	}
	refusal, err := s.widenTx(ctx, p, run, w, facts)
	if err != nil {
		return err
	}
	if ferr != nil && refusal == scope.RefusedOtherTask {
		refusal = scope.RefusedUnreadable
	}
	return s.widenRefused(ctx, p, run, w, refusal)
}

// widenGone reports whether the run ended or q was answered since the widening was first weighed.
func (s *Scheduler) widenGone(ctx context.Context, run model.Run, q *model.OwnerQuestion) (bool, error) {
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	if ended := cur.State.Terminal() && !run.State.Terminal(); ended || q == nil {
		return ended, nil
	}
	open, err := s.d.Store.OpenTaskQuestion(ctx, run.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: read the open question of %s: %w", run.TaskID, err)
	}
	return open.ID != q.ID, nil
}

// widenTx applies owner.AutoWidenTx in one transaction, with facts for the companion pass when set; a review result
// that cannot be read is a refusal.
func (s *Scheduler) widenTx(ctx context.Context, p config.Project, run model.Run, w widening,
	facts *scope.CompanionFacts) (scope.Refusal, error) {
	aw := owner.AutoWiden{Task: run.TaskID, RunID: run.ID, Paths: w.files, Enabled: p.ScopeAutoWiden, Why: w.why,
		Question: w.question, Shared: p.ScopeSharedPaths, Companions: facts}
	if p.Quality != nil {
		aw.GuardPaths = p.Quality.GuardPaths
	}
	if facts != nil {
		task, err := s.d.Store.Task(ctx, run.TaskID)
		if err != nil {
			return "", fmt.Errorf("sched: read task %s to widen its scope: %w", run.TaskID, err)
		}
		if aw.PR, err = s.heldPR(ctx, task); err != nil {
			return "", err
		}
	}
	var refusal scope.Refusal
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		refusal, err = owner.AutoWidenTx(ctx, tx, aw)
		return err
	})
	if errors.Is(err, owner.ErrReviewUnreadable) {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: review result unreadable; not widening",
			"paths", w.files, "err", err)
		return scope.RefusedUnreadable, nil
	}
	if err != nil {
		return "", fmt.Errorf("sched: widen the scope of %s by %v: %w", run.TaskID, w.files, err)
	}
	return refusal, nil
}
