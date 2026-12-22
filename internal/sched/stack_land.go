package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// landStack brings the stacked branch onto the base after its predecessor's merge (SCENARIOS CH-85, CH-86).
func (s *Scheduler) landStack(ctx context.Context, p config.Project, task model.Task, run model.Run, st model.RunStack) error {
	if s.d.Clock.Now().Before(s.stacks.retryAt[st.TaskID]) {
		return nil
	}
	var res ReplayResult
	s.inTree(ctx, p, task, run, st, func(ctx context.Context, tree, branch string) (err error) {
		res, err = s.d.stackWork().Replay(ctx, p, ReplayRequest{Tree: tree, Branch: branch, Synced: st.Synced, Head: st.Head})
		return err
	}, func(ctx context.Context, cur model.RunStack, err error) error {
		now, reported, readErr := s.stackNow(ctx, run.ID, model.RunReported)
		if readErr != nil {
			return readErr
		}
		if err != nil || (len(res.Dirty) > 0 && !reported) {
			return s.replayFailed(ctx, p, run, cur, err, reported)
		}
		switch {
		case len(res.Dirty) > 0:
			return s.replayDirty(ctx, p, now, cur, res.Dirty)
		case len(res.Conflicts) > 0:
			return s.replayConflict(ctx, p, now, cur, res.Conflicts, reported)
		}
		s.stackForget(cur.TaskID)
		cur.Ended = model.StackLanded
		return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunStack(ctx, cur); err != nil {
				return err
			}
			return stackEvent(ctx, tx, cur, model.StackStepLanded, fmt.Sprintf("task %s, which your branch was stacked on, "+
				"merged; fanin replayed your commits onto origin/%s (head %s): open the PR when your work is done", cur.On,
				p.Base, model.ShortHead(res.Head)))
		})
	})
	return nil
}

func (s *Scheduler) stackForget(id model.TaskID) {
	delete(s.stacks.tries, id)
	delete(s.stacks.retryAt, id)
	delete(s.stacks.checked, id)
}

// replayFailed retries a replay after RetryAfter and asks the owner once StackReplayTries are spent. A queued task's
// next worker gets the cause instead, as it has the worktree.
func (s *Scheduler) replayFailed(ctx context.Context, p config.Project, run model.Run, st model.RunStack, cause error,
	reported bool) error {
	if cause == nil {
		cause = errors.New("the worktree has uncommitted changes")
	}
	s.logFor(p.Name, st.TaskID, st.RunID).WarnContext(ctx, "sched: cannot replay the stacked branch", "err", cause)
	s.stacks.tries[st.TaskID]++
	if s.stacks.tries[st.TaskID] < StackReplayTries {
		s.stacks.retryAt[st.TaskID] = s.d.Clock.Now().Add(RetryAfter)
		return nil
	}
	s.stackForget(st.TaskID)
	st.Ended = model.StackConflict
	end := func(ctx context.Context, tx *store.Tx) (string, error) {
		if err := tx.SetRunStack(ctx, st); err != nil {
			return "", err
		}
		return StackReplayDetail + cause.Error(), stackEvent(ctx, tx, st, model.StackStepClash, conflictNote(st, p.Base, cause.Error()))
	}
	if reported {
		return s.askOwnerWith(ctx, p, run, end)
	}
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := end(ctx, tx)
		return err
	})
}

// replayDirty asks the worker to commit or drop what it left in the worktree; its next report lands the branch.
func (s *Scheduler) replayDirty(ctx context.Context, p config.Project, run model.Run, st model.RunStack, files []string) error {
	if s.stacks.tries[st.TaskID]++; s.stacks.tries[st.TaskID] >= StackReplayTries {
		return s.replayFailed(ctx, p, run, st, fmt.Errorf("uncommitted changes in %s", strings.Join(files, ", ")), true)
	}
	return s.stackBack(ctx, p, run, st, prompt.NudgeStackSync, fmt.Sprintf("task %s has merged, but your worktree has "+
		"uncommitted changes in %s; commit or drop them", st.On, strings.Join(files, ", ")), nil)
}

// conflictNote tells the worker of a branch that no longer builds on its predecessor what is left to do.
func conflictNote(st model.RunStack, base, what string) string {
	return fmt.Sprintf("%s (task %s, which your branch was stacked on, merged as one squash commit; merge origin/%s "+
		"and keep both changes. No PR is open yet: open it after the push and report `done_pr`)", what, st.On, base)
}

// replayConflict ends st and hands the conflict with its files to the worker: the conflict nudge for a reported run, a
// note for a queued task's next one (SCENARIOS CH-86).
func (s *Scheduler) replayConflict(ctx context.Context, p config.Project, run model.Run, st model.RunStack, files []string,
	reported bool) error {
	s.stackForget(st.TaskID)
	st.Ended = model.StackConflict
	note := conflictNote(st, p.Base, strings.Join(files, ", "))
	record := func(ctx context.Context, tx *store.Tx) error {
		return stackEvent(ctx, tx, st, model.StackStepClash, note)
	}
	if reported {
		return s.stackBack(ctx, p, run, st, prompt.NudgeConflict, note, record)
	}
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunStack(ctx, st); err != nil {
			return err
		}
		return record(ctx, tx)
	})
}

// stackChanged starts the normal PR flow of a landed branch whose run has reported (SCENARIOS CH-85).
func (s *Scheduler) stackChanged(ctx context.Context, p config.Project, ev model.Event) error {
	if ev.Attrs[model.AttrKind] != string(model.StackStepLanded) {
		return nil
	}
	run, reported, err := s.stackNow(ctx, ev.RunID, model.RunReported)
	if err != nil {
		return fmt.Errorf("sched: read the landed run %s: %w", ev.RunID, err)
	}
	if !reported || run.Result == nil {
		return nil
	}
	task, err := s.d.Store.Task(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", ev.TaskID, err)
	}
	if run.Result.Kind != model.ResultDonePR && !s.opensBranch(p) && s.endsWithPR(p, task) {
		return s.resumePushed(ctx, p, run, prompt.NudgeStackLanded, *run.Result)
	}
	return s.finishPR(ctx, p, ev)
}

// stackNoteOf is the note of the task's latest ended stack relation, empty when it has none.
func stackNoteOf(evs []model.Event) string {
	for _, ev := range slices.Backward(evs) {
		if ev.Type == model.EventStackChanged {
			return ev.Attrs[model.AttrNote]
		}
	}
	return ""
}

// stackSection are the rules of a stacked run its prompt ends with (SCENARIOS CH-78, CH-84).
func stackSection(st model.RunStack, base string, files []string) string {
	touched := "fanin could not read the files it changes; list them with `git diff --name-only origin/" + base + "..." + st.Synced + "`"
	if len(files) > 0 {
		touched = "the files it changes:\n- `" + strings.Join(files, "`\n- `") + "`"
	}
	return fmt.Sprintf(`## Stacked on another task's open PR

Your branch does not start at %[1]s: it builds on task %[2]s, whose PR #%[3]d (branch %[4]s, head %[5]s) is still in
review; %[6]s

- You may change these files where your own work needs it. Never revert or rework that task's change, and never push to
  its branch.
- When fanin tells you that the PR moved, merge it into your branch: %[7]s.
- Open no PR, whatever the rules above say: push your branch and report %[8]s with it. Once PR #%[3]d has merged, fanin
  brings your branch onto %[1]s and the PR is opened then.
`, "`"+base+"`", st.On, st.PR, "`"+st.Branch+"`", "`"+model.ShortHead(st.Synced)+"`", touched,
		"`git fetch origin "+st.Branch+" && git merge origin/"+st.Branch+"`", "`pushed`")
}
