package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// UnpushedDetail leads the question of a reported PR whose unpushed commits fanind could not read or push.
const UnpushedDetail = "unpushed commits of "

// errHeadBehind is a forge that still shows an older PR head than the one fanind saw on origin.
var errHeadBehind = errors.New("sched: the forge does not show the pushed head yet")

// expectedHead is the head sha origin has on branch after a push of run; old is the head from before it, "" while
// unknown; shown is set once the forge moved past old, and no later head is refused. refused marks a push origin
// refused: sha is then not on origin and old may be newer than it.
type expectedHead struct {
	run              model.RunID
	branch, sha, old string
	shown, refused   bool
}

// before is the head from before sha: e's old one unless that is sha itself, else gated.
func (e expectedHead) before(sha, gated string) string {
	if e.old == "" || e.old == sha {
		return gated
	}
	return e.old
}

// behind is errHeadBehind when head is run's branch at the commit from before the last push. The first other head
// read while old is unknown counts as old, so a newer push of the worker is taken (SCENARIOS GH-100).
func (s *GateControl) behind(run model.Run, head forge.PR) error {
	e := s.expected[run.TaskID]
	if e.run != run.ID || e.shown || head.HeadBranch != e.branch {
		return nil
	}
	if head.HeadSHA == e.sha || (e.old != "" && head.HeadSHA != e.old) {
		e.shown = true
		s.expected[run.TaskID] = e
		return nil
	}
	e.old = head.HeadSHA
	s.expected[run.TaskID] = e
	return fmt.Errorf("%w: %s is at %s, want %s", errHeadBehind, e.branch, head.HeadSHA, e.sha)
}

// awaitsHead reports whether run's gate has not started yet on a head fanind pushed.
func (s *GateControl) awaitsHead(run model.Run) bool {
	return run.State == model.RunReported && s.expected[run.TaskID].run == run.ID
}

// reportPush pushes what a finished run left unpushed, off the loop; the zero expectedHead means nothing was. With
// ErrPushRejected it is the worktree's head, and old is the other head origin has.
type reportPush func(ctx context.Context) (expectedHead, error)

// reportPushOf is the push of run's worktree; a run without an open worktree has nothing to push (SCENARIOS GH-100).
func (s *Scheduler) reportPushOf(ctx context.Context, p config.Project, run model.Run) (reportPush, error) {
	none := func(context.Context) (expectedHead, error) { return expectedHead{}, nil }
	if s.d.Branches == nil {
		return none, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return nil, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	tree, kept, err := s.keptTree(ctx, p, task, run)
	if err != nil {
		return nil, err
	}
	if !kept {
		return none, nil
	}
	branch, gated := cmp.Or(run.Branch, tree.Branch), s.heads.gated[run.TaskID]
	last := s.expected[run.TaskID]
	if last.run != run.ID || last.shown {
		last = expectedHead{}
	}
	return func(ctx context.Context) (expectedHead, error) {
		head, pushed, err := s.d.Branches.PushUnpushed(ctx, tree.Path, branch)
		want := expectedHead{run: run.ID, branch: branch, sha: head, old: last.before(head, gated)}
		log := s.logFor(p.Name, run.TaskID, run.ID)
		if errors.Is(err, ErrPushRejected) {
			remote, readErr := s.d.Branches.RemoteHead(ctx, tree.Path, branch)
			if readErr != nil {
				want.refused = true
				return want, fmt.Errorf("%w; the head of %s on origin is unread: %w", err, branch, readErr)
			}
			if remote != head {
				want.old, want.refused = remote, true
				return want, err
			}
			log.InfoContext(ctx, "sched: the worker pushed its commits itself", "branch", branch, "head", head)
			return want, nil
		}
		if err == nil && !pushed && last.refused {
			return s.landedHead(ctx, tree.Path, last, gated)
		}
		if err != nil || !pushed {
			return expectedHead{}, err
		}
		log.InfoContext(ctx, "sched: pushed the commits the worker left unpushed", "branch", branch, "head", head)
		return want, nil
	}, nil
}

// aheadRead reads run's worktree against a pushed head, off the loop.
type aheadRead func(ctx context.Context, head string) (TreeAhead, error)

// aheadOf is the worktree read of run; ok is false without an open worktree or a BranchWork that reads one (GH-117).
func (s *Scheduler) aheadOf(ctx context.Context, p config.Project, run model.Run) (aheadRead, bool, error) {
	ar, ok := s.d.Branches.(AheadReaders)
	if !ok {
		return nil, false, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return nil, false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	tree, kept, err := s.keptTree(ctx, p, task, run)
	if err != nil || !kept {
		return nil, false, err
	}
	return func(ctx context.Context, head string) (TreeAhead, error) { return ar.Ahead(ctx, tree.Path, head) }, true, nil
}

// landedHead expects the head origin has now that a retry after the refused push last found nothing left to push; it
// may be newer than the worktree's. An unread origin is one more refused try (SCENARIOS GH-100).
func (s *Scheduler) landedHead(ctx context.Context, tree string, last expectedHead, gated string) (expectedHead, error) {
	head, err := s.d.Branches.RemoteHead(ctx, tree, last.branch)
	if err != nil {
		return last, fmt.Errorf("%w: the head of %s on origin is unread: %w", ErrPushRejected, last.branch, err)
	}
	return expectedHead{run: last.run, branch: last.branch, sha: head, old: last.before(head, gated)}, nil
}

// pushAgain arms the head retry after a push refused over another head on origin and reports whether it did; that
// head is not gated meanwhile. A task that moved on is tried no more and asks nothing (SCENARIOS GH-100).
func (s *GateControl) pushAgain(ctx context.Context, p config.Project, run model.Run, ref string,
	want expectedHead, cause error) (bool, error) {
	if !errors.Is(cause, ErrPushRejected) {
		return false, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State != model.TaskRunning {
		return false, nil
	}
	s.expected[run.TaskID] = want
	again, err := s.headAgain(ctx, p, run, ref, cause)
	if !again {
		delete(s.expected, run.TaskID)
	}
	return again, err
}

// unpushedLeft asks the owner about commits that could not be read or pushed, unless the task moved on.
func (s *GateControl) unpushedLeft(ctx context.Context, p config.Project, run model.Run, ref string, cause error) error {
	delete(s.headReads, run.TaskID)
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil || task.State != model.TaskRunning {
		return err
	}
	return s.host.askOwnerErr(ctx, p, run, model.StopGate, cause, UnpushedDetail+ref+": "+cause.Error())
}
