package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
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

// HolderDiffReader reads what a task's branch changed; an optional part of a BranchWork (SCENARIOS SC-41).
type HolderDiffReader interface {
	// BranchFiles lists the files of branch's commits past origin's base, in tree and on origin, a renamed file under
	// both names; a tree that is not on branch, or is in a merge or rebase, is an error (SCENARIOS SC-47, SC-48).
	BranchFiles(ctx context.Context, p config.Project, tree, branch string) ([]string, error)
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
// origin, sorted.
func (g GitBranchWork) BranchFiles(ctx context.Context, p config.Project, tree, branch string) ([]string, error) {
	if branch == "" {
		return nil, fmt.Errorf("%w: read the branch diff in %s", ErrNoBranch, tree)
	}
	head, err := g.Head(ctx, tree)
	if err != nil {
		return nil, err
	}
	if head != branch {
		return nil, fmt.Errorf("%w: %s has %q checked out, want %q", errHolderBusy, tree, head, branch)
	}
	for _, ref := range []string{"MERGE_HEAD", "REBASE_HEAD"} {
		_, err := g.git(ctx, tree, "rev-parse", "-q", "--verify", ref)
		if err == nil {
			return nil, fmt.Errorf("%w: %s has a %s", errHolderBusy, tree, ref)
		}
		if exit := (*runtime.ExitError)(nil); !errors.As(err, &exit) || exit.Code != refAbsent {
			return nil, err
		}
	}
	origin, originDir, mirrored := g, tree, false
	if or, ok := g.Runner.(OriginRunner); ok {
		dir, r, err := or.OriginOf(ctx, tree)
		if err != nil {
			return nil, fmt.Errorf("sched: find the origin of %s: %w", tree, err)
		}
		if dir != "" {
			origin, originDir, mirrored = GitBranchWork{Runner: r}, dir, true
		}
	}
	base, pushed, err := origin.fetchHeads(ctx, originDir, p.Base, branch)
	if err != nil {
		return nil, err
	}
	treeBase := base
	if mirrored {
		treeBase = "refs/remotes/origin/" + p.Base // the tree's host lacks the commits just fetched into the mirror
	}
	files, err := g.diffFiles(ctx, tree, treeBase, localHeads+branch)
	if err != nil {
		return nil, err
	}
	if pushed != "" {
		ahead, err := origin.diffFiles(ctx, originDir, base, pushed)
		if err != nil {
			return nil, err
		}
		files = append(files, ahead...)
	}
	slices.Sort(files)
	return slices.DeleteFunc(slices.Compact(files), func(f string) bool { return f == "" }), nil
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

// errNoDiffReader is a started holder on a scheduler that cannot read branch diffs.
var errNoDiffReader = errors.New("sched: no reader for the branch diff of another started task")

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

// holderTrees lists the worktrees of the other started tasks that cover a file of files only by a glob or directory;
// one holderTree does not answer is left out, which refuses the widening (SCENARIOS SC-44, SC-50).
// nil means holders are not weighed by their diff: a sideBySide project (CH-62, CH-93) or a path that is no exact file.
func (s *Scheduler) holderTrees(ctx context.Context, p config.Project, id model.TaskID, files []string) (
	map[model.TaskID]worktree.Tree, error) {
	if sideBySide(p) || slices.ContainsFunc(files, func(f string) bool { return !scope.ExactFile(f) }) {
		return nil, nil
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the tasks of %s to weigh a widening of %s: %w", p.Name, id, err)
	}
	trees := map[model.TaskID]worktree.Tree{}
	for _, t := range tasks {
		if t.ID == id || t.State.Terminal() || !slices.ContainsFunc(scope.Inside(t.AllowedPaths, files),
			func(f string) bool { return !scope.NamedBy(t.AllowedPaths, f) }) {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return nil, fmt.Errorf("sched: read the runs of %s to weigh a widening of %s: %w", t.ID, id, err)
		}
		if !owner.HolderStarted(t, runs) {
			continue
		}
		tree, ok, err := s.holderTree(ctx, p, t, runs)
		if err != nil {
			return nil, err
		}
		if ok {
			trees[t.ID] = tree
		}
	}
	return trees, nil
}

// holderTree is the worktree of the started holder t; false without one, or when one of its runs recorded another branch
// or PR head than the worktree's (SCENARIOS SC-50).
func (s *Scheduler) holderTree(ctx context.Context, p config.Project, t model.Task, runs []model.Run) (
	worktree.Tree, bool, error) {
	var hint string
	if len(runs) > 0 {
		hint = runs[len(runs)-1].Hint
	}
	tree, ok, err := s.treeFor(ctx, p, t, hint)
	if err != nil || !ok {
		return worktree.Tree{}, false, err
	}
	if i := slices.IndexFunc(runs, func(r model.Run) bool { return r.Branch != "" && r.Branch != tree.Branch }); i >= 0 {
		s.logFor(p.Name, t.ID, runs[i].ID).WarnContext(ctx, "sched: recorded branch of another started task is not its worktree's",
			"recorded", runs[i].Branch, "worktree", tree.Branch)
		return worktree.Tree{}, false, nil
	}
	return tree, true, nil
}

// holderDiffs reads the branch diff of each tree; one that cannot be read is logged and left out, which refuses the
// widening (SCENARIOS SC-44).
func holderDiffs(ctx context.Context, log *slog.Logger, branches BranchWork, p config.Project,
	trees map[model.TaskID]worktree.Tree) map[model.TaskID][]string {
	if trees == nil {
		return nil
	}
	diffs := map[model.TaskID][]string{}
	for id, tree := range trees {
		files, err := []string(nil), errNoDiffReader
		if dr, ok := branches.(HolderDiffReader); ok {
			files, err = dr.BranchFiles(ctx, p, tree.Path, tree.Branch)
		}
		if err != nil {
			log.WarnContext(ctx, "sched: branch diff of another started task unreadable", "holder", id, "err", err)
			continue
		}
		diffs[id] = files
	}
	return diffs
}

// startCompanions reads the companion facts and the diffs of the started holders off the loop and weighs the widening
// again with them, before any replacement: done gets the result. Facts that cannot be read refuse it (SCENARIOS
// SC-37, SC-38, SC-41, SC-44).
func (s *Scheduler) startCompanions(ctx context.Context, p config.Project, run model.Run, w widening) error {
	trees, err := s.holderTrees(ctx, p, run.TaskID, w.files)
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		var facts *scope.CompanionFacts
		var diffs map[model.TaskID][]string
		at, ferr := s.d.onHostOf(ctx, p, run.TaskID)
		if ferr == nil {
			facts, ferr = companionFacts(ctx, s.d.Clashes, s.d.Branches, at)
		}
		if ferr == nil {
			diffs = holderDiffs(ctx, log, s.d.Branches, p, trees)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil {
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
	aw := owner.AutoWiden{Task: run.TaskID, RunID: run.ID, Paths: w.files, Enabled: p.ScopeAutoWiden, Why: w.why,
		Question: w.question, Shared: p.ScopeSharedPaths, Companions: facts, Diffs: diffs}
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
