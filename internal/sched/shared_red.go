package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The words of the shared-red hold (SCENARIOS FX-3).
const (
	// SharedRedGuide ends the prompt of a shared-red fix task.
	SharedRedGuide = "\n\nThe base branch is green, so the cause lies in the tests or the environment the PRs share. Find " +
		"the root cause and fix it for good; do not skip, retry or loosen the test. The PRs stay parked on the ci " +
		"hold until this task merges."
	// SharedRedFoldLead leads the part of a fix task's prompt that a folded cause adds.
	SharedRedFoldLead = "\n\nAlso red, folded into this task: "
	// SharedRedUnreadableDetail is the detail of a red whose failed log was unreadable; %s is the read error.
	SharedRedUnreadableDetail = "failed log unreadable, so this red counts toward no shared red: %s"
)

// sharedSeen is the red cause one PR task was last gated red on.
type sharedSeen struct {
	project string
	task    model.TaskID
	run     model.RunID
	pr      int
	key     string
	checks  []string
	tests   []string
	digest  string
}

// sharedRed records the red cause of run's PR and, when shared_red_min_prs open PRs of p are red on the same cause
// key, opens a branches ci hold with one fix task or folds the cause into the standing shared-red hold; the PRs then
// park through parkOnHold. A red without a readable failed log or without a failing test counts toward none
// (SCENARIOS FX-3).
func (s *Scheduler) sharedRed(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error {
	if p.SharedRedMinPRs < 1 || res.Cause != gate.CauseCI || len(res.Also) > 0 || len(res.Failed) == 0 ||
		s.d.FailLog == nil {
		delete(s.sharedReds, run.TaskID)
		return nil
	}
	d := s.ciDigest(ctx, p, run, pr)
	if d.Unreadable != "" {
		delete(s.sharedReds, run.TaskID)
		return s.sharedUnreadable(ctx, p, run, pr, res.Head, d.Unreadable)
	}
	c := d.Cause()
	if len(c.Tests) == 0 {
		delete(s.sharedReds, run.TaskID)
		return nil
	}
	seen := sharedSeen{project: p.Name, task: run.TaskID, run: run.ID, pr: pr, key: c.Key(),
		checks: distinctSorted(res.Failed), tests: c.Tests, digest: d.Render(digest.MaxBytes)}
	s.sharedReds[run.TaskID] = seen
	peers, err := s.sharedPeers(ctx, seen)
	if err != nil || len(peers) < p.SharedRedMinPRs {
		return err
	}
	h, held, err := s.activeCIHold(ctx, p.Name, "")
	switch {
	case err != nil:
		return fmt.Errorf("sched: %w", err)
	case !held:
		return s.openShared(ctx, p, peers)
	case h.Scope == model.HoldScopeBranches && strings.HasPrefix(h.Reason, model.SharedRedPrefix):
		return s.foldShared(ctx, p, h, peers)
	}
	return nil
}

// sharedPeers are the open PR tasks last gated red on seen's cause key, seen's own included, by PR number; an entry
// of a task that ended is dropped.
func (s *Scheduler) sharedPeers(ctx context.Context, seen sharedSeen) ([]sharedSeen, error) {
	var peers []sharedSeen
	for id, e := range s.sharedReds {
		if e.project != seen.project || e.key != seen.key {
			continue
		}
		task, err := s.d.Store.Task(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("sched: read task %s of a shared red: %w", id, err)
		}
		if task.State.Terminal() || task.State == model.TaskPostMerge {
			delete(s.sharedReds, id)
			continue
		}
		peers = append(peers, e)
	}
	slices.SortFunc(peers, func(a, b sharedSeen) int { return cmp.Compare(a.pr, b.pr) })
	return peers, nil
}

// sharedUnreadable records that run's red counts toward no shared red, as its failed log was unreadable.
func (s *Scheduler) sharedUnreadable(ctx context.Context, p config.Project, run model.Run, pr int, head,
	why string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		attrs := model.Attrs{model.AttrPR: strconv.Itoa(pr)}
		if head != "" {
			attrs[model.AttrHead] = head
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventSharedRedUnreadable, Project: p.Name,
			TaskID: run.TaskID, RunID: run.ID, Detail: fmt.Sprintf(SharedRedUnreadableDetail, why), Attrs: attrs})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the unreadable log of %s: %w", run.TaskID, err)
	}
	return nil
}

// openShared opens the branches ci hold of the shared red of peers on one fix task: the open lane task that fixes
// the same cause, else a new owner task of priority high in the fix lane.
func (s *Scheduler) openShared(ctx context.Context, p config.Project, peers []sharedSeen) error {
	first := peers[0]
	cause := model.FixCause{Key: first.key}.WithTests(first.tests...)
	checks, prs := sharedChecks(peers), sharedPRs(peers)
	title := fmt.Sprintf("%s (%s)", model.SharedRedPrefix+strings.Join(checks, ", "), testList(cause.Tests))
	var hold string
	var fix model.TaskID
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		m, dup, err := tx.LaneMatch(ctx, p.Name, "", cause)
		if err != nil {
			return err
		}
		fix = m.Task
		if !dup {
			if fix, err = tx.NextTaskID(ctx, p.Name); err != nil {
				return err
			}
			if err := tx.CreateTask(ctx, model.Task{ID: fix, Project: p.Name, Shape: model.ShapePR, Title: title,
				Prompt: sharedPrompt(title, peers) + SharedRedGuide, Priority: model.PriorityHigh, FixLane: true,
				OwnerTask: true}); err != nil {
				return err
			}
			if err := tx.SetFixCause(ctx, fix, cause); err != nil {
				return err
			}
		}
		if hold, err = tx.SetHold(ctx, model.Hold{Project: p.Name, Kind: model.HoldCI, Scope: model.HoldScopeBranches,
			PRs: prs, Reason: model.SharedRedPrefix + strings.Join(checks, ", "), FixTask: fix}); err != nil {
			return err
		}
		if err := linkShared(ctx, tx, peers, fix); err != nil {
			return err
		}
		return sharedOpened(ctx, tx, p, fix, hold, first.key, fmt.Sprintf("ci hold %s on fix task %s: %s red on %s",
			hold, fix, testList(cause.Tests), prList(prs)))
	})
	if err != nil {
		return fmt.Errorf("sched: open the shared-red hold of %s: %w", p.Name, err)
	}
	s.logFor(p.Name, fix, "").InfoContext(ctx, "sched: shared red opened a ci hold", "hold", hold, "prs", prs)
	return nil
}

// foldShared folds the shared red of peers into the standing shared-red hold h: its checks, PRs and fix cause
// gain theirs, and the fix task's prompt names it while the task has not started. A cause h already covers
// changes nothing.
func (s *Scheduler) foldShared(ctx context.Context, p config.Project, h model.Hold, peers []sharedSeen) error {
	first := peers[0]
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		have, err := tx.FixedSuspects(ctx, p.Name, h.FixTask)
		if err != nil {
			return err
		}
		checks := holdChecks(p, h)
		newTests := !containsAll(have, suspectKeys(first.tests))
		newChecks := !containsAll(checks, sharedChecks(peers))
		if !newTests && !newChecks {
			return nil
		}
		if err := linkShared(ctx, tx, peers, h.FixTask); err != nil {
			return err
		}
		checks = distinctSorted(append(checks, sharedChecks(peers)...))
		if err := tx.SetHoldReason(ctx, h.ID, model.SharedRedPrefix+strings.Join(checks, ", ")); err != nil {
			return err
		}
		prs := distinctSorted(append(slices.Clone(h.PRs), sharedPRs(peers)...))
		if err := tx.SetHoldPRs(ctx, h.ID, prs); err != nil {
			return err
		}
		if err := foldCause(ctx, tx, h.FixTask, first); err != nil {
			return err
		}
		if err := foldPrompt(ctx, tx, h.FixTask, peers); err != nil {
			return err
		}
		return sharedOpened(ctx, tx, p, h.FixTask, h.ID, first.key, fmt.Sprintf(
			"ci hold %s on fix task %s: folded in %s red on %s", h.ID, h.FixTask, testList(first.tests),
			prList(sharedPRs(peers))))
	})
	if err != nil {
		return fmt.Errorf("sched: fold a shared red into ci hold %s: %w", h.ID, err)
	}
	return nil
}

// foldCause adds the tests of seen to the cause fix task id fixes, so the lane matches them too.
func foldCause(ctx context.Context, tx *store.Tx, id model.TaskID, seen sharedSeen) error {
	c, _, err := tx.FixCause(ctx, id)
	if err != nil {
		return err
	}
	c = c.WithTests(seen.tests...)
	if c.Key == "" {
		c.Key = seen.key
	}
	return tx.SetFixCause(ctx, id, c)
}

// foldPrompt appends the folded red of peers to the prompt of fix task id while it has not started.
func foldPrompt(ctx context.Context, tx *store.Tx, id model.TaskID, peers []sharedSeen) error {
	started, err := tx.Started(ctx, id)
	if err != nil || started {
		return err
	}
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	next := task.Text()
	next.Prompt += SharedRedFoldLead + sharedPrompt(testList(peers[0].tests), peers)
	_, err = tx.EditTask(ctx, id, task.Revision, next)
	return err
}

// linkShared records each test of each peer as one fix task fixes, so parkOnHold parks a PR red only on them.
func linkShared(ctx context.Context, tx *store.Tx, peers []sharedSeen, fix model.TaskID) error {
	for _, e := range peers {
		for _, key := range suspectKeys(e.tests) {
			rows, err := tx.SuspectTests(ctx, e.project, key)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(rows, func(r model.SuspectTest) bool { return r.TaskID == e.task && r.FixTask == fix }) {
				continue
			}
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: e.project, Test: key, TaskID: e.task,
				RunID: e.run, FixTask: fix}); err != nil {
				return err
			}
		}
	}
	return nil
}

// sharedOpened appends shared_red_opened on fix task id.
func sharedOpened(ctx context.Context, tx *store.Tx, p config.Project, id model.TaskID, hold, key,
	detail string) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventSharedRedOpened, Project: p.Name, TaskID: id,
		Detail: detail, Attrs: model.Attrs{model.AttrHoldID: hold, model.AttrCause: strings.ReplaceAll(key, "\n", " ")}})
	return err
}

// sharedPrompt is lead, the PRs of peers and the digest of the first one's failed log.
func sharedPrompt(lead string, peers []sharedSeen) string {
	tasks := make([]string, len(peers))
	for i, e := range peers {
		tasks[i] = fmt.Sprintf("#%d (task %s)", e.pr, e.task)
	}
	return lead + "\n\nThe open PRs " + strings.Join(tasks, ", ") + " are red on the same cause while the base " +
		"branch is green.\n\nCI log digest:\n" + peers[0].digest
}

func sharedChecks(peers []sharedSeen) []string {
	var out []string
	for _, e := range peers {
		out = append(out, e.checks...)
	}
	return distinctSorted(out)
}

func sharedPRs(peers []sharedSeen) []int {
	out := make([]int, len(peers))
	for i, e := range peers {
		out[i] = e.pr
	}
	return distinctSorted(out)
}

func suspectKeys(tests []string) []string {
	out := make([]string, len(tests))
	for i, t := range tests {
		out[i] = model.SuspectKey(t)
	}
	return distinctSorted(out)
}

func testList(tests []string) string {
	return strings.Join(tests[:min(len(tests), ciTitleTests)], ", ")
}

func prList(prs []int) string {
	parts := make([]string, len(prs))
	for i, pr := range prs {
		parts[i] = "#" + strconv.Itoa(pr)
	}
	return strings.Join(parts, ", ")
}

func distinctSorted[T cmp.Ordered](s []T) []T {
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}
