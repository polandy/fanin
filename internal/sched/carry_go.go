package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// madeMerge remembers that fanind made base merge commit of task id; "" is a merge whose commit is unknown. The list is
// in memory only, so a merge from before a restart has no known author (SCENARIOS MG-43).
func (s *MergeQueue) madeMerge(id model.TaskID, commit string) {
	if commit != "" && !slices.Contains(s.made[id], commit) {
		s.made[id] = append(s.made[id], commit)
	}
}

// goEnd is why an owner's go does not cover a new head.
type goEnd string

// goCover is what the owner was asked about: the owner findings the gate had on head, and whether its go needs the
// confirm session.
type goCover struct {
	head     string
	findings []string
	session  bool
}

// forgetGo drops the go of task id and what its question asked about.
func (s *Scheduler) forgetGo(id model.TaskID) {
	delete(s.askedHead, id)
	delete(s.goHead, id)
	delete(s.covers, id)
}

// ownerFindings are the reasons res needs the owner for; another head's go covers none that it was not asked with.
func ownerFindings(res gate.Result) []string {
	switch {
	case res.Verdict == gate.Red && res.Cause == gate.CauseOwner:
		return res.Reasons
	case res.Verdict == gate.NoCI:
		return []string{"no CI ran on the head"}
	}
	return nil
}

// uncovered is why the go of task id for from does not cover res, "" when it was asked with every finding of res.
func (s *GateControl) uncovered(id model.TaskID, from string, res gate.Result) goEnd {
	found := ownerFindings(res)
	if len(found) == 0 {
		return ""
	}
	c := s.covers[id]
	if c.head != from {
		return goEnd("no record of what it covered: " + strings.Join(found, "; "))
	}
	found = slices.DeleteFunc(slices.Clone(found), func(f string) bool { return slices.Contains(c.findings, f) })
	if len(found) == 0 {
		return ""
	}
	return goEnd("it did not cover: " + strings.Join(found, "; "))
}

// settleGo judges a go of run's task given for another head than res is for off the loop, moves it there or ends it,
// and then runs next; without such a go next runs at once (SCENARIOS MG-43).
func (s *Scheduler) settleGo(ctx context.Context, p config.Project, run model.Run, res gate.Result,
	next func(context.Context) error) error {
	id, head := run.TaskID, res.Head
	from := s.goHead[id]
	if from == "" || head == "" || from == head {
		return next(ctx)
	}
	short, err := s.goShort(ctx, id, from, res)
	if err != nil {
		return err
	}
	made := slices.Clone(s.made[id])
	return s.aside(ctx, p, run, func(ctx context.Context) asideEnd {
		why := s.goCrosses(ctx, p, run, from, head, made)
		return func(ctx context.Context, live bool) error {
			if !live {
				return nil
			}
			why = cmp.Or(why, s.givenUp(id), s.uncovered(id, from, res), short)
			if err := s.moveGo(ctx, p, run, from, head, why); err != nil {
				return err
			}
			return next(ctx)
		}
	})
}

// givenUp is why the go of task id ends when no merge is to run on it any more, "" while one is.
func (s *MergeQueue) givenUp(id model.TaskID) goEnd {
	if s.goAgain[id] {
		return ""
	}
	return "the merge it was for was given up"
}

// moveGo carries the go of run's task from from to head, or ends it when why says it does not cover head.
func (s *Scheduler) moveGo(ctx context.Context, p config.Project, run model.Run, from, head string, why goEnd) error {
	if why != "" {
		return s.endGo(ctx, p, run, head, why)
	}
	return s.carryGo(ctx, p, run, from, head)
}

// goCrosses walks from head to back to from and returns "" when every commit between is a pure base merge fanind
// made, each judged on its own; anything else, or anything unreadable, is the reason the go ends.
func (s *Scheduler) goCrosses(ctx context.Context, p config.Project, run model.Run, from, to string,
	made []string) goEnd {
	pm, ok := s.d.Branches.(PureMerges)
	if !ok {
		return "the branch work cannot check a merge"
	}
	_, has, err := s.taskTree(ctx, p, run)
	if err != nil {
		return goEnd("unreadable: " + err.Error())
	}
	if !has {
		return "the task has no worktree to check the merge in"
	}
	cur := to
	for range made {
		if !slices.Contains(made, cur) {
			break
		}
		parent, err := pm.PureMerge(ctx, p, cur)
		switch {
		case errors.Is(err, ErrNotPure):
			return goEnd(err.Error())
		case err != nil:
			return goEnd("unreadable: " + err.Error())
		case parent == from:
			return ""
		}
		cur = parent
	}
	return goEnd("fanind did not make commit " + cur)
}

// carryGo moves the standing go of run's task from from to head, with its event in one transaction.
func (s *Scheduler) carryGo(ctx context.Context, p config.Project, run model.Run, from, head string) error {
	id := run.TaskID
	s.goHead[id] = head
	err := s.goEvent(ctx, p, run, model.EventGoCarried, from, head,
		fmt.Sprintf("go carried from %s to %s: pure merge of %s", from, head, p.Base))
	if err != nil {
		s.goHead[id] = from
		return err
	}
	if c, ok := s.covers[id]; ok && c.head == from {
		s.covers[id] = goCover{head: head, findings: c.findings}
	}
	return nil
}

// endGo ends the go of run's task, if it has one, because of why; head is the head it does not cover, "" when none is
// known yet.
func (s *Scheduler) endGo(ctx context.Context, p config.Project, run model.Run, head string, why goEnd) error {
	id := run.TaskID
	from, again := s.goHead[id], s.goAgain[id]
	if from == "" {
		return nil
	}
	delete(s.goHead, id)
	delete(s.goAgain, id)
	err := s.goEvent(ctx, p, run, model.EventGoEnded, from, head, fmt.Sprintf("go for %s ended: %s", from, why))
	if err != nil {
		s.goHead[id] = from
		if again {
			s.goAgain[id] = true
		}
	}
	return err
}

// draftGo is why the go of a PR that turned into a draft ends.
const draftGo goEnd = "the PR is a draft"

// draftEnd ends the go of merge j, whose PR the re-gate read as a draft, and gates the PR again, which asks anew.
func (s *Scheduler) draftEnd(ctx context.Context, j mergeJob) error {
	if err := s.endGo(ctx, j.p, j.run, j.goHead, draftGo); err != nil {
		return err
	}
	return s.gateTurn(ctx, j.p, j.run, j.pr)
}

// goEvent appends typ for the go of run's task together with the changed loop state.
func (s *Scheduler) goEvent(ctx context.Context, p config.Project, run model.Run, typ model.EventType, from, head,
	detail string) error {
	attrs := model.Attrs{model.AttrFrom: from}
	if head != "" {
		attrs[model.AttrHead] = head
	}
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: p.Name, TaskID: run.TaskID, RunID: run.ID,
			Detail: detail, Attrs: attrs})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record %s of %s: %w", typ, run.TaskID, err)
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: go settled on a new head", "event", detail, "from", from, "head", head)
	return nil
}

// standGo keeps the go of task id for the next final gate answer, which merges on it or judges it (settleGo).
func (s *MergeQueue) standGo(id model.TaskID) {
	if s.goHead[id] != "" {
		s.goAgain[id] = true
	}
}

// movedEnd ends a merge the forge refused for a moved head: own when the new head differs from head only by merge
// commits (MG-37). Whether the owner's go covers the new head is judged once its gate is green (MG-43).
func (s *Scheduler) movedEnd(ctx context.Context, j mergeJob, head string) mergeEnd {
	return mergeEnd{moved: true, own: s.baseMergedHead(ctx, j, head) != ""}
}

// baseMergedHead returns the PR's current head when it differs from approved only by merge commits (fanind's own
// base sync); "" for any other move or anything unreadable.
func (s *Scheduler) baseMergedHead(ctx context.Context, j mergeJob, approved string) string {
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	cur, err := s.openHead(ctx, j)
	if err != nil {
		log.WarnContext(ctx, "sched: moved head unreadable; the move counts", "err", err)
		return ""
	}
	if cur == "" || cur == approved {
		return ""
	}
	only, err := s.onlyMerges(ctx, j.p, j.run, approved, cur)
	if err != nil || !only {
		log.InfoContext(ctx, "sched: the new head holds more than a base merge; the move counts", "from", approved,
			"head", cur, "err", err)
		return ""
	}
	return cur
}

// openHead reads the head of j's PR; "" when the PR is not open or no gate reads the forge.
func (s *Scheduler) openHead(ctx context.Context, j mergeJob) (string, error) {
	if s.d.Gates == nil {
		return "", nil
	}
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	if err != nil {
		return "", fmt.Errorf("sched: read the forge of %s: %w", j.ref(), err)
	}
	pr, err := r.PR(ctx, target.Repo, target.Number)
	if err != nil {
		return "", fmt.Errorf("sched: read the head of %s: %w", j.ref(), err)
	}
	if pr.State != forge.StateOpen {
		return "", nil
	}
	return pr.HeadSHA, nil
}

// onlyMerges reports whether to adds only merge commits to from in the worktree of run's task; false when the branch
// work cannot compare or the task has no worktree.
func (s *Scheduler) onlyMerges(ctx context.Context, p config.Project, run model.Run, from, to string) (bool, error) {
	bm, ok := s.d.Branches.(BaseMerges)
	if !ok {
		return false, nil
	}
	tree, has, err := s.taskTree(ctx, p, run)
	if err != nil || !has {
		return false, err
	}
	return bm.OnlyMerges(ctx, tree, from, to)
}

// taskTree is the worktree path of run's task; has is false when the task has none.
func (s *Scheduler) taskTree(ctx context.Context, p config.Project, run model.Run) (path string, has bool, err error) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return "", false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	tree, has, err := s.treeFor(ctx, p, task, run.Hint)
	return tree.Path, has, err
}
