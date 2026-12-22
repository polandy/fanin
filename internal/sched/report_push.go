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
// unknown; shown is set once the forge moved past old, and no later head is refused.
type expectedHead struct {
	run              model.RunID
	branch, sha, old string
	shown            bool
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

// reportPush pushes what a finished run left unpushed, off the loop; the zero expectedHead means nothing was.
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
	branch, old := cmp.Or(run.Branch, tree.Branch), s.heads.gated[run.TaskID]
	return func(ctx context.Context) (expectedHead, error) {
		head, pushed, err := s.d.Branches.PushUnpushed(ctx, tree.Path, branch)
		if err != nil || !pushed {
			return expectedHead{}, err
		}
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: pushed the commits the worker left unpushed",
			"branch", branch, "head", head)
		return expectedHead{run: run.ID, branch: branch, sha: head, old: old}, nil
	}, nil
}

// unpushedLeft asks the owner about commits that could not be read or pushed, unless the task moved on.
func (s *GateControl) unpushedLeft(ctx context.Context, p config.Project, run model.Run, ref string, cause error) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil || task.State != model.TaskRunning {
		return err
	}
	return s.host.askOwnerErr(ctx, p, run, model.StopGate, cause, UnpushedDetail+ref+": "+cause.Error())
}
