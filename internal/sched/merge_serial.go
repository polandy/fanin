package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// The details a merge leaves on its task (SCENARIOS MG-1 to MG-8).
const (
	// MergedDetail leads the detail of a merged task.
	MergedDetail = "merged "
	// MergeErrorDetail leads the detail of a merge that went to the owner.
	MergeErrorDetail = "ERROR "
	// ConflictRunDetail leads the detail of the fresh run a not-mergeable merge starts.
	ConflictRunDetail = "merge conflict, new run: "
	// MergeHeldNote is the middle of a merge a hold paused.
	MergeHeldNote = ": merge held "
	// RegateDetail leads the detail of a task whose re-gate under the lock was red.
	RegateDetail = "re-gate "
	// CIHeldDetail is logged for a task a CI hold keeps from a fresh worker.
	CIHeldDetail = "paused: CI held, no new worker"
	// StopHeldDetail is logged for a task a stop hold keeps from a fresh worker (SCENARIOS MG-9, GH-20).
	StopHeldDetail = "paused: stop hold, no new worker"
	// CIFixTitle leads the title of the owner task a red base branch creates.
	CIFixTitle = model.CIFixPrefix
	// CleanupFailed is logged when the cleanup after a merge left something behind.
	CleanupFailed = "sched: cleanup after the merge left something behind; remove it by hand"
	// liftNote leads the part of a merged detail that names a lifted CI hold and its nudges.
	liftNote = "; ci hold "
	// noResultKind names the missing result of a run that reported none.
	noResultKind = "none"
)

// ErrMergeDeps is a Merger without the hook runner or the state directory it needs.
var ErrMergeDeps = errors.New("sched: merge deps incomplete")

// ErrNoMergePR is a gating task whose merge was asked for that has no PR (SCENARIOS MG-40).
var ErrNoMergePR = errors.New("sched: gating task without a PR")

// NoMergePRLog is the warning of a merge refused with ErrNoMergePR.
const NoMergePRLog = "sched: gating task has no PR to merge"

// Merger squash-merges one green PR bound to head; a moved head is forge.ErrHeadMoved, an empty one forge.ErrNoHead.
type Merger interface {
	Merge(ctx context.Context, p config.Project, pr int, head string) error
}

// Cleaner removes the branches and worktree of a merged PR; *cleanup.Cleaner is the real one.
type Cleaner interface {
	Cleanup(ctx context.Context, p config.Project, task model.TaskID, pr int) error
}

// Worktrees creates or reuses a run's worktree and branch; *worktree.Maker is the real one (SCENARIOS SP-12).
type Worktrees interface {
	Prepare(ctx context.Context, p config.Project, t worktree.Tree) error
	// Release removes the clean, pushed worktree at path and its local branch (SP-19).
	Release(ctx context.Context, p config.Project, path, branch string) error
	Adoptable(ctx context.Context, p config.Project, path string) error // nil when the worktree at path is clean (SP-35)
	ReapTrees
}

// PostMerge runs a project's post-merge hook under its hold; *hook.Hook is the real one.
type PostMerge interface {
	Run(ctx context.Context, req hook.Request) error
}

// PreGoCheck runs a project's pre-go check on a PR's branch; *hook.PreGo is the real one.
type PreGoCheck interface {
	Run(ctx context.Context, req hook.PreGoRequest) (string, error)
}

// BaseCI reads the head of a project's base branch and the checks on it.
type BaseCI interface {
	BaseChecks(ctx context.Context, p config.Project) (forge.BranchHead, error)
}

// FailLogs reads the tail of the failed CI step's log of PR pr of a project.
type FailLogs interface {
	FailedLog(ctx context.Context, p config.Project, pr int) (string, error)
}

// BaseFailLogs is what a FailLogs may also offer: the failed log of a commit, such as the red head of the base branch.
type BaseFailLogs interface {
	FailedLogOn(ctx context.Context, p config.Project, sha string) (string, error)
}

// ReviewTexts reads the text of the latest review comment of PR pr of a project, whole, Blockers first.
type ReviewTexts interface {
	ReviewText(ctx context.Context, p config.Project, pr int) (string, error)
}

// checkMergeDeps refuses a Merger whose hook could not run.
func checkMergeDeps(d Deps) error {
	if d.Merger != nil && (d.Hook == nil || d.StateDir == "") {
		return fmt.Errorf("%w: Deps.Merger is set without Deps.Hook or Deps.StateDir; set both", ErrMergeDeps)
	}
	return nil
}

// startMerge begins the merge of a gating task's PR (mergePR); a task already merging, or no Merger, merges nothing,
// and a standing block asks the owner instead (SCENARIOS MG-41). regate, or a newest result that is no done_pr of
// that PR, reads the gate again under the lock (SCENARIOS MG-40).
func (s *MergeQueue) startMerge(ctx context.Context, p config.Project, id model.TaskID, regate bool) error {
	if s.d.Merger == nil {
		return nil
	}
	merging, err := s.host.hasLease(ctx, id, model.LeaseMerge)
	if err != nil || merging || s.host.waiting(id, model.LeaseMerge) {
		return err
	}
	checking, err := s.host.hasLease(ctx, id, model.LeasePreGo)
	if err != nil {
		return err
	}
	if checking || s.host.waiting(id, model.LeasePreGo) {
		s.goAgain[id] = true
		return nil
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s for its merge: %w", id, err)
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s for its merge: %w", id, err)
	}
	if task.State != model.TaskGating {
		return nil
	}
	if run, ok := standingBlock(runs); ok && task.Shape == model.ShapePR {
		return s.host.askBlocked(ctx, p, run)
	}
	run, pr, ok := mergePR(task, runs)
	if !ok {
		return s.noMergePR(ctx, p, id, runs)
	}
	regate = regate || !holdsPR(run) || run.Result.PR != pr
	return s.beginMerge(ctx, mergeJob{p: p, run: run, pr: pr, shape: task.Shape, regate: regate})
}

// noMergePR logs and returns ErrNoMergePR for gating task id with the kind of its newest run's result.
func (s *MergeQueue) noMergePR(ctx context.Context, p config.Project, id model.TaskID, runs []model.Run) error {
	var run model.RunID
	kind := noResultKind
	if len(runs) > 0 {
		last := runs[len(runs)-1]
		run = last.ID
		if last.Result != nil {
			kind = string(last.Result.Kind)
		}
	}
	s.logFor(p.Name, id, run).WarnContext(ctx, NoMergePRLog, "result", kind)
	return fmt.Errorf("%w: task %s, newest result %s; report done_pr with the PR number", ErrNoMergePR, id, kind)
}

// beginMerge takes the merge lease of j, marks it in the loop state and runs it off the loop; an expired lease
// retries the merge (SCENARIOS WD-9, MG-22).
func (s *MergeQueue) beginMerge(ctx context.Context, j mergeJob) error {
	id := j.run.TaskID
	delete(s.host.heldMerges(), id)
	delete(s.goAgain, id)
	delete(s.mergeErr, id)
	if j.goHead = s.goHead[id]; j.goHead != "" {
		j.regate = true
	}
	if j.readyHead = s.readyHead[id]; j.readyHead == "" && !j.regate {
		s.logFor(j.p.Name, id, j.run.ID).WarnContext(ctx, "sched: merge without a green head; it re-gates first",
			"pr", j.ref())
		j.regate = true
	}
	j.sync = s.syncs[id]
	l, actx, err := s.host.takeLeaseAt(ctx, j.p, id, model.LeaseMerge, j.ref(), s.hookResultPath(j), func(ctx context.Context) error {
		return s.host.mergeExpired(ctx, j)
	})
	if err != nil {
		return err
	}
	j.lease = l
	if err := s.host.flushLoop(ctx); err != nil {
		s.host.endLease(ctx, l)
		return err
	}
	log := s.logFor(j.p.Name, id, j.run.ID)
	s.host.goCounted(actx, log, func(ctx context.Context) {
		end := s.mergeOnce(ctx, j)
		s.host.post(ctx, func(ctx context.Context) { s.mergeEnded(ctx, j, end) })
	})
	return nil
}

// retryHeld starts again every merge of project a hold paused, with a re-gate (SCENARIOS MG-4, MG-8).
func (s *MergeQueue) retryHeld(ctx context.Context, project string) error {
	for id, j := range s.host.heldMerges() {
		if j.p.Name != project {
			continue
		}
		if err := s.startMerge(ctx, j.p, id, true); err != nil {
			return err
		}
	}
	return nil
}

// mergeOnce runs one merge under the project lock: holds, the base CI, the re-gate after a wait, the merge and the
// hook. It runs off the loop and touches only the store and the collaborators.
func (s *MergeQueue) mergeOnce(ctx context.Context, j mergeJob) mergeEnd {
	req := store.LockRequest{Project: j.p.Name, Holder: string(j.run.TaskID), Lease: j.p.Merge.LockLease.Std()}
	waited := false
	err := s.d.Store.AcquireLock(ctx, req)
	if errors.Is(err, store.ErrLockHeld) {
		waited = true
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, "sched: merge waits for the project lock",
			"pr", j.ref(), "err", err)
		err = s.d.Store.WaitLock(ctx, req, j.p.Merge.LockWait.Std())
	}
	var held *store.LockHeldError
	if errors.As(err, &held) {
		return mergeEnd{owner: fmt.Sprintf("%s%s: merge lock of project %s held for over %s by %s; end or release "+
			"that holder", MergeErrorDetail, j.ref(), j.p.Name, held.Waited, held.Holder)}
	}
	if err != nil {
		return mergeEnd{err: fmt.Errorf("take the merge lock of %s: %w", j.p.Name, err)}
	}
	stop := s.renewLock(ctx, j, req)
	defer stop()
	end := s.mergeLocked(ctx, j, waited || j.regate)
	if err := s.d.Store.ReleaseLock(ctx, j.p.Name, req.Holder); err != nil && ctx.Err() == nil {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).WarnContext(ctx,
			"sched: merge lock not released; it frees when the lease ends", "pr", j.ref(), "err", err)
	}
	return end
}

// mergeLocked is the part of a merge that runs under the lock.
func (s *MergeQueue) mergeLocked(ctx context.Context, j mergeJob, regate bool) mergeEnd {
	switch j.resume {
	case resumeHook:
		return s.runHook(ctx, j, "")
	case resumeRecord:
		return s.host.recordAgain(ctx, j)
	}
	if end, stop := s.host.mergeDropped(ctx, j); stop {
		return end
	}
	fixFor, err := s.ciHoldFixedBy(ctx, j)
	if err != nil {
		return mergeEnd{err: err}
	}
	if j.resume == resumeMerge {
		if end, done := s.host.mergedBefore(ctx, j, fixFor); done {
			return end
		}
	}
	base, stop, through := s.baseCI(ctx, j, fixFor)
	if stop {
		return base
	}
	if end, held := s.mergeHeld(ctx, j, through); held {
		return end
	}
	head := cmp.Or(j.goHead, j.readyHead)
	if regate {
		end, green, stop := s.regate(ctx, j)
		if stop {
			end.own = end.moved && s.host.syncMoved(ctx, j)
			return end
		}
		head = green
	}
	if head == "" {
		return mergeEnd{owner: fmt.Sprintf("%s%s: %v", MergeErrorDetail, j.ref(), forge.ErrNoHead)}
	}
	if end, stop := s.host.preMerge(ctx, j, head); stop {
		return end
	}
	err = s.d.Merger.Merge(ctx, j.p, j.pr, head)
	if errors.Is(err, forge.ErrHeadMoved) {
		return s.host.movedEnd(ctx, j, head)
	}
	detail := mergeFailDetail(j, err)
	switch {
	case errors.Is(err, forge.ErrMergePolicy):
		return mergeEnd{policy: true, head: head, owner: detail}
	case errors.Is(err, forge.ErrNotMergeable):
		return mergeEnd{conflict: true, owner: detail}
	case err != nil:
		return mergeEnd{owner: detail}
	}
	return s.afterMerge(ctx, s.host.withDiffLines(ctx, j), fixFor, head)
}

// renewLock keeps the lease alive at half its length until the returned stop is called.
func (s *MergeQueue) renewLock(ctx context.Context, j mergeJob, req store.LockRequest) (stop func()) {
	done := make(chan struct{})
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-s.d.Clock.After(req.Lease / 2):
			}
			if err := s.d.Store.RenewLock(ctx, req); err != nil && ctx.Err() == nil {
				log.ErrorContext(ctx, "sched: merge lock not renewed; it frees when the lease ends", "err", err)
			}
		}
	})
	return func() { close(done) }
}

// mergeEnded applies a merge attempt on the loop.
func (s *MergeQueue) mergeEnded(ctx context.Context, j mergeJob, end mergeEnd) {
	if ctx.Err() != nil || !s.host.endLease(ctx, j.lease) || end.err == nil && s.host.gone(ctx, j.run.TaskID) {
		return
	}
	if end.err == nil {
		s.host.retryDone(j.run.TaskID, model.LeaseMerge)
	}
	var err error
	switch {
	case end.err != nil && end.retry != retryNone:
		err = s.host.mergeStoreError(ctx, j, end)
	case end.err != nil:
		err = end.err
	case end.held:
		s.host.heldMerges()[j.run.TaskID] = j
		err = s.heldStill(ctx, j)
	case len(end.clashed) > 0:
		s.goAgain[j.run.TaskID] = true
		err = s.host.clashTell(ctx, j.p, end.clashed, true)
	case end.red != nil && (s.host.verifiable(j.run.TaskID, *end.red) || s.host.reviewable(j.run.TaskID, *end.red)):
		err = s.host.goBackground(ctx, j, *end.red)
	case end.red != nil && j.shape == model.ShapePR:
		s.goAgain[j.run.TaskID] = true
		err = s.host.redPR(ctx, j.p, j.run, j.pr, *end.red)
	case end.red != nil:
		err = s.regateRed(ctx, j, *end.red)
	case end.policy && !s.policyRefusedBefore(j.run.TaskID, end.head):
		s.policyRefused[j.run.TaskID] = end.head
		s.goAgain[j.run.TaskID] = true
		err = s.host.gateTurn(ctx, j.p, j.run, j.pr)
	case end.pending:
		s.goAgain[j.run.TaskID] = true
		err = s.host.gateTurn(ctx, j.p, j.run, j.pr)
	case end.draft:
		err = s.host.gateTurn(ctx, j.p, j.run, j.pr)
	case end.sync != nil:
		err = s.host.awaitSync(ctx, j.p, j.run, *end.sync)
	case end.moved:
		err = s.host.headMoved(ctx, j, end.carry, end.own)
	case end.conflict:
		delete(s.policyRefused, j.run.TaskID)
		s.forgetMoves(j.run.TaskID)
		err = s.host.conflictRun(ctx, j, end.owner)
	case end.merged != "":
		delete(s.policyRefused, j.run.TaskID)
		s.forgetMoves(j.run.TaskID)
		err = s.mergeDone(ctx, j, end.merged)
	case end.owner != "":
		delete(s.policyRefused, j.run.TaskID)
		s.forgetMoves(j.run.TaskID)
		err = s.host.giveUpMerge(ctx, j.p, j.run, model.StopOther, end.owner)
	}
	if err != nil {
		s.mergeErr[j.run.TaskID] = true
		s.host.failRun(ctx, j.p.Name, j.run, fmt.Errorf("sched: merge %s of %s: %w", j.ref(), j.run.TaskID, err))
	}
}

// heldStill retries a held merge whose hold was lifted before the loop recorded it as held.
func (s *MergeQueue) heldStill(ctx context.Context, j mergeJob) error {
	_, held, err := s.d.Store.MergeHold(ctx, j.p.Name, j.run.TaskID, j.pr)
	if err != nil || held {
		return err
	}
	return s.startMerge(ctx, j.p, j.run.TaskID, true)
}

// regateRed sends the worker back to work with the gate's reasons; its next green merges on the standing go.
func (s *MergeQueue) regateRed(ctx context.Context, j mergeJob, res gate.Result) error {
	s.goAgain[j.run.TaskID] = true
	if waits, err := s.host.awaitSlot(ctx, j.p, j.run); waits || err != nil {
		return err
	}
	if err := s.host.backToWork(ctx, j.p, j.run, RegateDetail+j.ref()+" "+res.String()); err != nil {
		return err
	}
	j.run.State = model.RunWorking
	return s.host.nudgeWith(ctx, j.p, j.run, prompt.NudgeRegate, prompt.Vars{Hint: j.ref() + " " + res.String()},
		nil, nil)
}
