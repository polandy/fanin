package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

const (
	// OwnRedNudges is how many reports of an own red send a task's worker back; the next asks the owner (BR-18).
	OwnRedNudges = 1
	// OwnRedDetail leads the detail that names an own red's checks and commits (BR-18).
	OwnRedDetail = "own red in scope: "
	// OwnRedUnreadLog is logged when an unreadable answer leaves a red not the PR's own (BR-18).
	OwnRedUnreadLog = "sched: cannot tell whether the red is the PR's own; the report goes the usual way"
)

// errNoOwnRedRead is a setup that cannot compare a PR's red with its merge base.
var errNoOwnRedRead = errors.New("sched: no PR view, merge base, commit checks or worktree to compare the red with")

// ownRedReport is the report of a run whose red is being read, or was answered as not the PR's own.
type ownRedReport struct {
	res      model.Result
	answered bool
}

// ownRedRead answers the red checks and commits of a PR's own red, or "" for any other red.
type ownRedRead func(ctx context.Context) (string, error)

// ownRedPath is the file of the red test a blocked report names, when the report can be an own red.
func ownRedPath(task model.Task, res model.Result) (string, bool) {
	reason := res.Reason == model.ReasonVerifyRedOutsideDiff || res.Reason == model.ReasonNeedsDecision
	if task.Shape != model.ShapePR || task.PR <= 0 || !reason || res.Test == "" || len(res.WidenPaths) > 0 {
		return "", false
	}
	path, _, _ := strings.Cut(res.Test, ":")
	return path, inPaths(path, task.AllowedPaths)
}

// ownRedInScope reads off the loop whether the red a worker reported is its own PR's and inside its paths, and takes
// the report until the answer is in; an own red sends the worker back, then asks the owner (SCENARIOS BR-18).
func (s *Scheduler) ownRedInScope(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) (bool, error) {
	if at, ok := s.ownRed[run.ID]; ok && at.res.Same(res) {
		return !at.answered, nil
	}
	path, ok := ownRedPath(task, res)
	if !ok {
		return false, nil
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	read, err := s.ownRedReadOf(ctx, p, task, run)
	if err != nil {
		log.WarnContext(ctx, OwnRedUnreadLog, "err", err)
		return false, nil
	}
	s.ownRed[run.ID] = ownRedReport{res: res}
	s.goCounted(ctx, log, func(ctx context.Context) {
		red, err := read(ctx)
		s.post(ctx, func(ctx context.Context) {
			if err != nil {
				log.WarnContext(ctx, OwnRedUnreadLog, "err", err)
			}
			if err := s.ownRedAnswered(ctx, p, run.ID, res, path, red); err != nil {
				s.failWith(ctx, log, err)
			}
		})
	})
	return true, nil
}

// ownRedReadOf is the comparison of task's PR head with the merge base of run's worktree.
func (s *Scheduler) ownRedReadOf(ctx context.Context, p config.Project, task model.Task,
	run model.Run) (ownRedRead, error) {
	bases, hasBases := s.d.Branches.(MergeBases)
	checks, hasChecks := s.d.FailLog.(BaseChecks)
	if s.d.PRs == nil || !hasBases || !hasChecks {
		return nil, errNoOwnRedRead
	}
	tree, has, err := s.treeFor(ctx, p, task, run.Hint)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, errNoOwnRedRead
	}
	return func(ctx context.Context) (string, error) {
		pr, err := s.d.PRs.PRView(ctx, p, task.PR)
		if err != nil {
			return "", fmt.Errorf("sched: read PR #%d: %w", task.PR, err)
		}
		red, settled := redChecks(pr.Checks)
		if !settled || len(red) == 0 {
			return "", nil
		}
		sha, err := bases.MergeBase(ctx, p, tree.Path)
		if err != nil {
			return "", fmt.Errorf("sched: merge base in %s: %w", tree.Path, err)
		}
		base, err := checks.ChecksOn(ctx, p, sha)
		if err != nil {
			return "", fmt.Errorf("sched: checks of merge base %s: %w", sha, err)
		}
		if !greenOn(base, red) {
			return "", nil
		}
		names := make([]string, len(red))
		for i, c := range red {
			names[i] = c.Name
		}
		return fmt.Sprintf("%s; head %s, merge base %s", strings.Join(names, ", "), shortID(pr.HeadSHA), shortID(sha)), nil
	}, nil
}

func shortID(sha string) string { return sha[:min(shortSHA, len(sha))] }

// redChecks are the failed checks of checks; settled is false while one is pending. A status nobody posted is no job.
func redChecks(checks []forge.Check) (red []forge.Check, settled bool) {
	for _, c := range forge.LatestPerCheck(checks) {
		switch {
		case c.State == forge.CheckPending && !c.Expected:
			return nil, false
		case c.State == forge.CheckFailure:
			red = append(red, c)
		}
	}
	return red, true
}

// greenOn reports whether base has a check of red, has every one it has as a success and nothing pending.
func greenOn(base, red []forge.Check) bool {
	if _, settled := redChecks(base); !settled {
		return false
	}
	states := map[[2]string]forge.CheckState{}
	for _, c := range forge.LatestPerCheck(base) {
		states[[2]string{c.Workflow, c.Name}] = c.State
	}
	found := false
	for _, c := range red {
		state, ok := states[[2]string{c.Workflow, c.Name}]
		if ok && state != forge.CheckSuccess {
			return false
		}
		found = found || ok
	}
	return found
}

// ownRedAnswered applies the read of report res, unless the task or the report moved on meanwhile.
func (s *Scheduler) ownRedAnswered(ctx context.Context, p config.Project, id model.RunID, res model.Result,
	path, red string) error {
	if at, ok := s.ownRed[id]; !ok || !at.res.Same(res) {
		return nil
	}
	defer delete(s.ownRed, id)
	run, err := s.d.Store.Run(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", id, err)
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State != model.TaskRunning || run.State != model.RunReported || run.Result == nil || !run.Result.Same(res) {
		return nil
	}
	if red == "" {
		s.ownRed[id] = ownRedReport{res: res, answered: true}
		return s.blocked(ctx, p, task, run, res)
	}
	n, err := s.nudgesOf(ctx, task.ID, prompt.NudgeOwnRed)
	if err != nil {
		return err
	}
	if n >= OwnRedNudges {
		detail := BlockedDetail + run.Worker.Agent + ": " + OwnRedDetail + red + ": " + res.Text
		return s.askOwnerAttrs(ctx, p, run, model.StopOwnRed, model.Attrs{model.AttrResume: model.AttrTrue},
			fixedDetail(model.CapField(detail)))
	}
	return s.sendBack(ctx, p, run, path, red)
}

// sendBack sets run working again and nudges it to fix the own red of path.
func (s *Scheduler) sendBack(ctx context.Context, p config.Project, run model.Run, path, red string) error {
	now := s.d.Clock.Now()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(prompt.NudgeOwnRed)); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: OwnRedDetail + red,
			Attrs: model.Attrs{model.AttrKind: string(model.NudgeKindVerifyRed)}}); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: send %s back to work for its own red: %w", run.TaskID, err)
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, prompt.NudgeOwnRed, prompt.Vars{Hint: path}, nil, nil)
}
