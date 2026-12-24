package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/worktree"
)

// errNoDiffReader is a started holder on a scheduler that cannot read branch diffs.
var errNoDiffReader = errors.New("sched: no reader for the branch diff of another started task")

// errHolderPR is a PR of a started holder that is not on the branch of its worktree.
var errHolderPR = errors.New("sched: PR of another started task is not on the branch of its worktree")

// startedHolder is a started task as its diff is read: its worktree and the PRs it holds or ever reported, sorted.
type startedHolder struct {
	tree worktree.Tree
	prs  []int
}

func (h startedHolder) same(o startedHolder) bool {
	return h.tree == o.tree && slices.Equal(h.prs, o.prs)
}

// startedHolders lists the other started tasks that cover a file of files only by a glob or directory; one that holder
// does not answer is left out, which refuses the widening (SCENARIOS SC-44, SC-50, SC-51).
// nil means holders are not weighed by their diff: a sideBySide project (CH-62, CH-93) or a path that is no exact file.
func (s *Scheduler) startedHolders(ctx context.Context, p config.Project, id model.TaskID, files []string) (
	map[model.TaskID]startedHolder, error) {
	if sideBySide(p) || slices.ContainsFunc(files, func(f string) bool { return !scope.ExactFile(f) }) {
		return nil, nil
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the tasks of %s to weigh a widening of %s: %w", p.Name, id, err)
	}
	holders := map[model.TaskID]startedHolder{}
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
		h, ok, err := s.holder(ctx, p, t, runs)
		if err != nil {
			return nil, err
		}
		if ok {
			holders[t.ID] = h
		}
	}
	return holders, nil
}

// holder is the worktree and the PRs of the started task t; false without a worktree, when one of its runs recorded
// another branch than the worktree's (SCENARIOS SC-50), or when it reported a PR fanind cannot name (SC-51).
func (s *Scheduler) holder(ctx context.Context, p config.Project, t model.Task, runs []model.Run) (
	startedHolder, bool, error) {
	var hint string
	if len(runs) > 0 {
		hint = runs[len(runs)-1].Hint
	}
	tree, ok, err := s.treeFor(ctx, p, t, hint)
	if err != nil || !ok {
		return startedHolder{}, false, err
	}
	if i := slices.IndexFunc(runs, func(r model.Run) bool { return r.Branch != "" && r.Branch != tree.Branch }); i >= 0 {
		s.logFor(p.Name, t.ID, runs[i].ID).WarnContext(ctx, "sched: recorded branch of another started task is not its worktree's",
			"recorded", runs[i].Branch, "worktree", tree.Branch)
		return startedHolder{}, false, nil
	}
	evs, err := s.reportEvents(ctx, t.ID)
	if err != nil {
		return startedHolder{}, false, err
	}
	prs, ok := reportedPRs(t, runs, evs)
	if !ok {
		s.logFor(p.Name, t.ID, "").WarnContext(ctx, "sched: another started task reported a PR its events do not name")
		return startedHolder{}, false, nil
	}
	return startedHolder{tree: tree, prs: prs}, true, nil
}

// reportEvents lists the progress, late_result and result_reported events of task id in append order.
func (s *Scheduler) reportEvents(ctx context.Context, id model.TaskID) ([]model.Event, error) {
	var out []model.Event
	for _, typ := range []model.EventType{model.EventProgress, model.EventLateResult, model.EventResultReported} {
		evs, err := s.d.Store.TaskEventsOfType(ctx, id, typ)
		if err != nil {
			return nil, fmt.Errorf("sched: read the reports of %s: %w", id, err)
		}
		out = append(out, evs...)
	}
	slices.SortFunc(out, func(a, b model.Event) int { return cmp.Compare(a.Seq, b.Seq) })
	return out, nil
}

// reportedPRs lists the PR of t and each one its runs reported, also a late or overwritten report, sorted; false when
// a run reported a PR no event or result names (SCENARIOS SC-51).
func reportedPRs(t model.Task, runs []model.Run, evs []model.Event) ([]int, bool) {
	prs := map[int]bool{t.PR: true}
	results := map[model.RunID]int{}
	for _, r := range runs {
		if r.Result != nil {
			prs[r.Result.PR], results[r.ID] = true, r.Result.PR
		}
	}
	// refused runs were sent back for the PR description; unnamed ones have a done_pr event written before AttrPR.
	named, refused, unnamed := map[model.RunID]bool{}, map[model.RunID]bool{}, map[model.RunID]bool{}
	for _, ev := range evs {
		if ev.Type == model.EventProgress && ev.Attrs[model.AttrDescriptionRefused] != "" {
			refused[ev.RunID] = true
		}
		if ev.Type != model.EventResultReported && ev.Type != model.EventLateResult {
			continue
		}
		if unnamed[ev.RunID] {
			return nil, false // the result of the run may be this later report's
		}
		pr, err := strconv.Atoi(ev.Attrs[model.AttrPR])
		switch {
		case err == nil:
			prs[pr], named[ev.RunID] = true, true
		case ev.Detail != string(model.ResultDonePR):
			continue
		case !named[ev.RunID]:
			unnamed[ev.RunID] = true
		}
		delete(refused, ev.RunID)
	}
	for id := range unnamed {
		if results[id] == 0 {
			return nil, false
		}
	}
	delete(prs, 0)
	return slices.Sorted(maps.Keys(prs)), len(refused) == 0
}

// holderDiffs reads the branch diff of each holder whose PRs are all on that branch; one that cannot be read or has
// another PR is logged and left out, which refuses the widening (SCENARIOS SC-44, SC-51). Call it off the loop.
func (s *Scheduler) holderDiffs(ctx context.Context, log *slog.Logger, p config.Project,
	holders map[model.TaskID]startedHolder) map[model.TaskID][]string {
	if holders == nil {
		return nil
	}
	diffs := map[model.TaskID][]string{}
	for id, h := range holders {
		files, err := s.holderDiff(ctx, p, h)
		if err != nil {
			log.WarnContext(ctx, "sched: branch diff of another started task unreadable", "holder", id, "err", err)
			continue
		}
		diffs[id] = files
	}
	return diffs
}

// holderDiff is the branch diff of h once the forge names that branch as the head of each of its PRs.
func (s *Scheduler) holderDiff(ctx context.Context, p config.Project, h startedHolder) ([]string, error) {
	dr, ok := s.d.Branches.(HolderDiffReader)
	if !ok {
		return nil, errNoDiffReader
	}
	for _, pr := range h.prs {
		if s.d.PRs == nil {
			return nil, ErrNoPRView
		}
		view, err := s.d.PRs.PRView(ctx, p, pr)
		if err != nil {
			return nil, fmt.Errorf("sched: read the head of #%d: %w", pr, err)
		}
		if view.Fork || view.HeadBranch != h.tree.Branch {
			return nil, fmt.Errorf("%w: #%d heads %q (fork %t), want %q", errHolderPR, pr, view.HeadBranch, view.Fork,
				h.tree.Branch)
		}
	}
	return dr.BranchFiles(ctx, p, h.tree.Path, h.tree.Branch)
}

// sameHolders is diffs without the holders whose worktree, branch or reported PRs changed since read (SCENARIOS SC-51).
func (s *Scheduler) sameHolders(ctx context.Context, p config.Project, id model.TaskID, files []string,
	read map[model.TaskID]startedHolder, diffs map[model.TaskID][]string) (map[model.TaskID][]string, error) {
	if diffs == nil {
		return nil, nil
	}
	now, err := s.startedHolders(ctx, p, id, files)
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(diffs, func(id model.TaskID, _ []string) bool {
		h, ok := now[id]
		return !ok || !h.same(read[id])
	})
	return diffs, nil
}
