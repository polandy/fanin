package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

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

// BranchDiff is what a task's branch changed: the files, sorted, and its head commit on origin, "" for a branch origin
// does not have.
type BranchDiff struct {
	Files  []string
	Pushed string
}

// HolderDiffReader reads what a task's branch changed; an optional part of a BranchWork (SCENARIOS SC-41).
type HolderDiffReader interface {
	// BranchFiles lists the files of branch's commits past origin's base, in tree and on origin, a renamed file under
	// both names; a tree that is not on branch, or is in a merge or rebase, is an error (SCENARIOS SC-47, SC-48).
	BranchFiles(ctx context.Context, p config.Project, tree, branch string) (BranchDiff, error)
}

// OriginRunner is a runner whose worktrees may be on a host without an origin (SCENARIOS SC-49).
type OriginRunner interface {
	// OriginOf names the repository that stands in for tree's origin and its runner; "" means tree has its own origin.
	OriginOf(ctx context.Context, tree string) (string, runtime.Runner, error)
}

// errHolderBusy is a worktree whose branch cannot be judged: not checked out, or in a merge or rebase.
var errHolderBusy = errors.New("sched: worktree is not at rest on its task's branch")

// refAbsent is the exit code of git rev-parse -q --verify for a ref that does not exist.
const refAbsent = 1

// BranchFiles lists the files branch, checked out and at rest in tree, changed since it left origin's base, there or on
// origin.
func (g GitBranchWork) BranchFiles(ctx context.Context, p config.Project, tree, branch string) (BranchDiff, error) {
	if branch == "" {
		return BranchDiff{}, fmt.Errorf("%w: read the branch diff in %s", ErrNoBranch, tree)
	}
	head, err := g.Head(ctx, tree)
	if err != nil {
		return BranchDiff{}, err
	}
	if head != branch {
		return BranchDiff{}, fmt.Errorf("%w: %s has %q checked out, want %q", errHolderBusy, tree, head, branch)
	}
	for _, ref := range []string{"MERGE_HEAD", "REBASE_HEAD"} {
		_, err := g.git(ctx, tree, "rev-parse", "-q", "--verify", ref)
		if err == nil {
			return BranchDiff{}, fmt.Errorf("%w: %s has a %s", errHolderBusy, tree, ref)
		}
		if exit := (*runtime.ExitError)(nil); !errors.As(err, &exit) || exit.Code != refAbsent {
			return BranchDiff{}, err
		}
	}
	origin, originDir, mirrored := g, tree, false
	if or, ok := g.Runner.(OriginRunner); ok {
		dir, r, err := or.OriginOf(ctx, tree)
		if err != nil {
			return BranchDiff{}, fmt.Errorf("sched: find the origin of %s: %w", tree, err)
		}
		if dir != "" {
			origin, originDir, mirrored = GitBranchWork{Runner: r}, dir, true
		}
	}
	base, pushed, err := origin.fetchHeads(ctx, originDir, p.Base, branch)
	if err != nil {
		return BranchDiff{}, err
	}
	treeBase := base
	if mirrored {
		treeBase = "refs/remotes/origin/" + p.Base // the tree's host lacks the commits just fetched into the mirror
	}
	files, err := g.diffFiles(ctx, tree, treeBase, localHeads+branch)
	if err != nil {
		return BranchDiff{}, err
	}
	if pushed != "" {
		ahead, err := origin.diffFiles(ctx, originDir, base, pushed)
		if err != nil {
			return BranchDiff{}, err
		}
		files = append(files, ahead...)
	}
	slices.Sort(files)
	files = slices.DeleteFunc(slices.Compact(files), func(f string) bool { return f == "" })
	return BranchDiff{Files: files, Pushed: pushed}, nil
}

// diffFiles lists the files tip changed since it left base in dir, NUL-split as git prints them.
func (g GitBranchWork) diffFiles(ctx context.Context, dir, base, tip string) ([]string, error) {
	out, err := g.git(ctx, dir, "diff", "--name-only", "--no-renames", "-z", base+"..."+tip, "--")
	return strings.Split(out, "\x00"), err
}

// fetchHeads fetches the heads of base and branch on origin into tree and moves none of its refs, which a lease push
// relies on; pushed is "" for a branch origin does not have (SCENARIOS SC-48).
func (g GitBranchWork) fetchHeads(ctx context.Context, tree, base, branch string) (baseSHA, pushed string, err error) {
	baseRef, branchRef := localHeads+base, localHeads+branch
	out, err := g.git(ctx, tree, "ls-remote", "origin", baseRef, branchRef)
	if err != nil {
		return "", "", err
	}
	heads := map[string]string{}
	for line := range strings.Lines(out) {
		sha, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		heads[name] = sha
	}
	if heads[baseRef] == "" {
		return "", "", fmt.Errorf("sched: git ls-remote origin %s in %s answered %q, want its head", baseRef, tree, out)
	}
	fetch := []string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", "--refmap=", "origin", baseRef}
	if heads[branchRef] != "" {
		fetch = append(fetch, branchRef)
	}
	if _, err := g.git(ctx, tree, fetch...); err != nil {
		return "", "", err
	}
	return heads[baseRef], heads[branchRef], nil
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

// startCompanions reads the companion facts and the diffs of the started holders off the loop and weighs the widening
// again with them, before any replacement: done gets the result. Facts that cannot be read refuse it (SCENARIOS
// SC-37, SC-38, SC-41, SC-44).
func (s *Scheduler) startCompanions(ctx context.Context, p config.Project, run model.Run, w widening) error {
	holders, err := s.startedHolders(ctx, p, run.TaskID, w.files)
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.headStep(ctx, log, p, run.TaskID, func(ctx context.Context) {
		var facts *scope.CompanionFacts
		var diffs map[model.TaskID][]string
		at, ferr := s.d.onHostOf(ctx, p, run.TaskID)
		if ferr == nil {
			facts, ferr = companionFacts(ctx, s.d.Clashes, s.d.Branches, at)
		}
		if ferr == nil {
			diffs = s.holderDiffs(ctx, log, p, w.files, holders)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil {
				return
			}
			diffs, err := s.sameHolders(ctx, p, run.TaskID, w.files, holders, diffs)
			if err != nil {
				s.fail(ctx, err)
				return
			}
			if err := s.weighCompanions(ctx, p, run, w, facts, diffs, ferr); err != nil {
				s.fail(ctx, err)
			}
		})
	})
	return nil
}

// weighCompanions is the loop part of startCompanions; a run that ended or a question answered meanwhile drops it.
// With unreadable facts only the rule without companions can still pass: the scope or its holders may have changed.
func (s *Scheduler) weighCompanions(ctx context.Context, p config.Project, run model.Run, w widening,
	facts *scope.CompanionFacts, diffs map[model.TaskID][]string, ferr error) error {
	if gone, err := s.widenGone(ctx, run, w.question); err != nil || gone {
		return err
	}
	if took, err := s.asHint(ctx, run, w); took || err != nil {
		return err
	}
	if ferr != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx,
			"sched: companion facts unreadable; weighing without companions", "paths", w.files, "err", ferr)
		facts, diffs = nil, nil
	}
	refusal, err := s.widenTx(ctx, p, run, w, facts, diffs)
	if err != nil {
		return err
	}
	if ferr != nil && refusal == scope.RefusedOtherTask {
		refusal = scope.RefusedUnreadable
	}
	return s.widenRefused(ctx, p, run, w, refusal)
}

// recordRefused writes auto_refused with rule for the worker's scope question q; no question or no rule writes nothing
// (SCENARIOS SC-46).
func (s *Scheduler) recordRefused(ctx context.Context, q *model.OwnerQuestion, rule scope.Refusal) error {
	if q == nil || rule == "" {
		return nil
	}
	if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return owner.RefuseWidenTx(ctx, tx, *q, rule)
	}); err != nil {
		return fmt.Errorf("sched: record the refused scope question %s of %s: %w", q.ID, q.TaskID, err)
	}
	return nil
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

// widenTx applies owner.AutoWidenTx in one transaction, with facts for the companion pass and the holders' diffs when
// set; a review result that cannot be read is a refusal.
func (s *Scheduler) widenTx(ctx context.Context, p config.Project, run model.Run, w widening,
	facts *scope.CompanionFacts, diffs map[model.TaskID][]string) (scope.Refusal, error) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return "", fmt.Errorf("sched: read task %s to widen its scope: %w", run.TaskID, err)
	}
	aw := owner.AutoWiden{Fenced: s.fenceKept(task), Task: run.TaskID, RunID: run.ID, Paths: w.files, Enabled: p.ScopeAutoWiden, Why: w.why,
		Question: w.question, Shared: p.ScopeSharedPaths, Companions: facts, Diffs: diffs}
	if p.Quality != nil {
		aw.GuardPaths = p.Quality.GuardPaths
	}
	if facts != nil {
		if aw.PR, err = s.heldPR(ctx, task); err != nil {
			return "", err
		}
	}
	var refusal scope.Refusal
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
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
