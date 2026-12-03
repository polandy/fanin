package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// The details a merge leaves on its task (SCENARIOS MG-1 to MG-8).
const (
	// MergedDetail leads the detail of a merged task.
	MergedDetail = "merged "
	// MergeErrorDetail leads the detail of a merge that went to the owner.
	MergeErrorDetail = "ERROR "
	// MergeHeldNote is the middle of a merge a hold paused.
	MergeHeldNote = ": merge held "
	// RegateDetail leads the detail of a task whose re-gate under the lock was red.
	RegateDetail = "re-gate "
	// CIHeldDetail is logged for a task a CI hold keeps from a fresh worker.
	CIHeldDetail = "paused: CI held, no new worker"
	// StopHeldDetail is logged for a task a stop hold keeps from a fresh worker (SCENARIOS MG-9, GH-20).
	StopHeldDetail = "paused: stop hold, no new worker"
	// CIFixTitle leads the title of the owner task a red base branch creates.
	CIFixTitle = "fix red CI on "
	// CleanupFailed is logged when the cleanup after a merge left something behind.
	CleanupFailed = "sched: cleanup after the merge left something behind; remove it by hand"
	// liftNote leads the part of a merged detail that names a lifted CI hold and its nudges.
	liftNote = "; ci hold "
)

// ErrMergeDeps is a Merger without the hook runner or the state directory it needs.
var ErrMergeDeps = errors.New("sched: merge deps incomplete")

// Merger squash-merges one green PR bound to head ("" is the current head); a moved head is forge.ErrHeadMoved.
type Merger interface {
	Merge(ctx context.Context, p config.Project, pr int, head string) error
}

// Cleaner removes the branches and worktree of a merged PR; *cleanup.Cleaner is the real one.
type Cleaner interface {
	Cleanup(ctx context.Context, p config.Project, pr int) error
}

// Worktrees creates or reuses a run's worktree and branch; *worktree.Maker is the real one (SCENARIOS SP-12).
type Worktrees interface {
	Prepare(ctx context.Context, p config.Project, t worktree.Tree) error
	// Release removes the clean, pushed worktree at path and its local branch (SCENARIOS SP-19).
	Release(ctx context.Context, p config.Project, path, branch string) error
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

// ReviewTexts reads the text of the latest review comment of PR pr of a project, whole, Blockers first.
type ReviewTexts interface {
	ReviewText(ctx context.Context, p config.Project, pr int) (string, error)
}

// mergeJob is one merge attempt of a gating task after the owner's go.
type mergeJob struct {
	p   config.Project
	run model.Run
	pr  int
	// shape is the task's: a red re-gate of a PR task takes the PR path's nudges.
	shape model.Shape
	// regate reads the gate again under the lock: another merge may have landed since the last read.
	regate bool
	// heldWhy is the detail of the hold that paused the merge.
	heldWhy string
	// resume is what a restart left of the merge (SCENARIOS SP-18).
	resume resumeKind
	// lease covers the merge in the store (SCENARIOS WD-9).
	lease store.Lease
	// goHead is the head the owner's go was given for; the re-gate merges only that head (SCENARIOS MG-12).
	goHead string
}

// resumeKind is the part of a merge a restart cut off.
type resumeKind int

const (
	_ resumeKind = iota // no restart cut the merge off
	// resumeMerge reads the forge first: the merge may have landed before the stop.
	resumeMerge
	// resumeHook runs only the hook of a recorded merge.
	resumeHook
)

func (j mergeJob) ref() string { return "#" + strconv.Itoa(j.pr) }

// mergeEnd is what a merge attempt left for the loop to do.
type mergeEnd struct {
	// held pauses the merge until the hold is lifted; heldWhy is its detail.
	held    bool
	heldWhy string
	// red is a red re-gate: the worker gets a nudge.
	red *gate.Result
	// pending re-reads the gate; the merge follows its green.
	pending bool
	// moved is a head other than the one the merge was for: the new head waits for a new gate and go.
	moved bool
	// owner moves the task to needs_owner with this detail.
	owner string
	// merged ends the merged task done with this detail.
	merged string
	err    error
}

// checkMergeDeps refuses a Merger whose hook could not run.
func checkMergeDeps(d Deps) error {
	if d.Merger != nil && (d.Hook == nil || d.StateDir == "") {
		return fmt.Errorf("%w: Deps.Merger is set without Deps.Hook or Deps.StateDir; set both", ErrMergeDeps)
	}
	return nil
}

// startMerge begins the merge of a gating task whose latest run reported a PR; a task already merging, or no
// Merger, merges nothing. regate reads the gate again under the lock.
func (s *Scheduler) startMerge(ctx context.Context, p config.Project, id model.TaskID, regate bool) error {
	if s.d.Merger == nil {
		return nil
	}
	if merging, err := s.hasLease(ctx, id, model.LeaseMerge); err != nil || merging {
		return err
	}
	checking, err := s.hasLease(ctx, id, model.LeasePreGo)
	if err != nil {
		return err
	}
	if checking {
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
	if task.State != model.TaskGating || len(runs) == 0 {
		return nil
	}
	run := runs[len(runs)-1]
	if run.Result == nil || run.Result.Kind != model.ResultDonePR {
		return nil
	}
	return s.beginMerge(ctx, mergeJob{p: p, run: run, pr: run.Result.PR, shape: task.Shape, regate: regate})
}

// ownerGo applies the owner's go on task id: under merge.policy go it is for the head of the ready verdict.
func (s *Scheduler) ownerGo(ctx context.Context, p config.Project, id model.TaskID) error {
	if h := s.readyHead[id]; h != "" {
		s.goHead[id] = h
	}
	return s.startMerge(ctx, p, id, false)
}

// beginMerge takes the merge lease of j, marks it in the loop state and runs it off the loop; an expired lease asks
// the owner (SCENARIOS WD-9).
func (s *Scheduler) beginMerge(ctx context.Context, j mergeJob) error {
	id := j.run.TaskID
	delete(s.held, id)
	delete(s.goAgain, id)
	if j.goHead = s.goHead[id]; j.goHead != "" {
		j.regate = true
	}
	l, actx, err := s.takeLease(ctx, j.p, id, model.LeaseMerge, j.ref(), func(ctx context.Context) error {
		return s.askLive(ctx, j.p, j.run, MergeErrorDetail+j.ref()+": "+ErrLeaseExpired.Error())
	})
	if err != nil {
		return err
	}
	j.lease = l
	if err := s.flushLoop(ctx); err != nil {
		s.endLease(ctx, l)
		return err
	}
	log := s.logFor(j.p.Name, id, j.run.ID)
	safego.Go(actx, log, func(ctx context.Context) {
		end := s.mergeOnce(ctx, j)
		s.post(ctx, func(ctx context.Context) { s.mergeEnded(ctx, j, end) })
	})
	return nil
}

// retryHeld starts again every merge of project a hold paused, with a re-gate (SCENARIOS MG-4, MG-8).
func (s *Scheduler) retryHeld(ctx context.Context, project string) error {
	for id, j := range s.held {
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
func (s *Scheduler) mergeOnce(ctx context.Context, j mergeJob) mergeEnd {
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
func (s *Scheduler) mergeLocked(ctx context.Context, j mergeJob, regate bool) mergeEnd {
	if j.resume == resumeHook {
		return s.runHook(ctx, j, "")
	}
	if end, stop := s.mergeDropped(ctx, j); stop {
		return end
	}
	fixFor, err := s.ciHoldFixedBy(ctx, j)
	if err != nil {
		return mergeEnd{err: err}
	}
	if j.resume == resumeMerge {
		if end, done := s.mergedBefore(ctx, j, fixFor); done {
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
	head := j.goHead
	if regate {
		end, green, stop := s.regate(ctx, j)
		if stop {
			return end
		}
		head = green
	}
	err = s.d.Merger.Merge(ctx, j.p, j.pr, head)
	if errors.Is(err, forge.ErrHeadMoved) {
		return mergeEnd{moved: true}
	}
	if err != nil {
		return mergeEnd{owner: fmt.Sprintf("%s%s: merge failed: %v", MergeErrorDetail, j.ref(), err)}
	}
	return s.afterMerge(ctx, j, fixFor)
}

// regate reads the gate again under the lock and returns the green head the merge binds to (MG-2, MG-6, MG-12).
func (s *Scheduler) regate(ctx context.Context, j mergeJob) (end mergeEnd, head string, stop bool) {
	if s.d.Gates == nil {
		return mergeEnd{owner: MergeErrorDetail + j.ref() + ": " + GateUnreadNote}, "", true
	}
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	if err == nil {
		var res gate.Result
		if res, err = gate.Read(ctx, r, target); err == nil && res.Wait == gate.WaitAdvisory {
			// The gate was green before, so its advisory wait is used up (GH-23).
			target.AdvisoryDone = true
			res, err = gate.Read(ctx, r, target)
		}
		if err == nil {
			switch {
			case res.Verdict.IsGreen() && j.goHead != "" && res.Head != j.goHead:
				return mergeEnd{moved: true}, "", true
			case res.Verdict.IsGreen():
				return mergeEnd{}, res.Head, false
			case res.Verdict == gate.Pending:
				return mergeEnd{pending: true}, "", true
			}
			return mergeEnd{red: &res}, "", true
		}
	}
	return mergeEnd{owner: fmt.Sprintf("%s%s: re-gate unreadable: %v", MergeErrorDetail, j.ref(), err)}, "", true
}

// renewLock keeps the lease alive at half its length until the returned stop is called.
func (s *Scheduler) renewLock(ctx context.Context, j mergeJob, req store.LockRequest) (stop func()) {
	done := make(chan struct{})
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	safego.Go(ctx, log, func(ctx context.Context) {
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
func (s *Scheduler) mergeEnded(ctx context.Context, j mergeJob, end mergeEnd) {
	if ctx.Err() != nil || !s.endLease(ctx, j.lease) || end.err == nil && s.gone(ctx, j.run.TaskID) {
		return
	}
	var err error
	switch {
	case end.err != nil:
		err = end.err
	case end.held:
		j.heldWhy = end.heldWhy
		s.held[j.run.TaskID] = j
		err = s.heldStill(ctx, j)
	case end.red != nil && j.shape == model.ShapePR:
		s.goAgain[j.run.TaskID] = true
		err = s.redPR(ctx, j.p, j.run, j.pr, *end.red)
	case end.red != nil:
		err = s.regateRed(ctx, j, *end.red)
	case end.pending:
		s.goAgain[j.run.TaskID] = true
		err = s.gateTurn(ctx, j.p, j.run, j.pr)
	case end.moved:
		delete(s.goHead, j.run.TaskID)
		err = s.gateTurn(ctx, j.p, j.run, j.pr)
	case end.merged != "":
		err = s.mergeDone(ctx, j, end.merged)
	case end.owner != "":
		err = s.askOwner(ctx, j.p, j.run, end.owner)
	}
	if err != nil {
		s.failRun(ctx, j.p.Name, j.run, fmt.Errorf("sched: merge %s of %s: %w", j.ref(), j.run.TaskID, err))
	}
}

// heldStill retries a held merge whose hold was lifted before the loop recorded it as held.
func (s *Scheduler) heldStill(ctx context.Context, j mergeJob) error {
	_, held, err := s.d.Store.MergeHold(ctx, j.p.Name, j.run.TaskID)
	if err != nil || held {
		return err
	}
	return s.startMerge(ctx, j.p, j.run.TaskID, true)
}

// regateRed sends the worker back to work with the gate's reasons; its next green merges on the standing go.
func (s *Scheduler) regateRed(ctx context.Context, j mergeJob, res gate.Result) error {
	s.goAgain[j.run.TaskID] = true
	if err := s.backToWork(ctx, j.p, j.run, RegateDetail+j.ref()+" "+res.String()); err != nil {
		return err
	}
	j.run.State = model.RunWorking
	return s.nudgeWith(ctx, j.p, j.run, prompt.NudgeRegate, prompt.Vars{Hint: j.ref() + " " + res.String()},
		nil, nil)
}
