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
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/worktree"
)

// errNoDiffReader is a started holder on a scheduler that cannot read branch diffs.
var errNoDiffReader = errors.New("sched: no reader for the branch diff of another started task")

// errHolderPR is a PR of a started holder that is not on the branch of its worktree.
var errHolderPR = errors.New("sched: PR of another started task is not at the head of its worktree's branch")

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

// holder is the worktree and the PRs of the started task t; false without a worktree, or when the store names another
// branch for t than the worktree's, or a report it cannot name (SCENARIOS SC-50, SC-51, SC-53).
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
	evs, err := s.nameEvents(ctx, t.ID)
	if err != nil {
		return startedHolder{}, false, err
	}
	open, err := s.d.Store.OpenResources(ctx, p.Name)
	if err != nil {
		return startedHolder{}, false, fmt.Errorf("sched: read the local branches of %s: %w", t.ID, err)
	}
	names, ok := namesOf(t, runs, evs, open)
	if !ok {
		s.logFor(p.Name, t.ID, "").WarnContext(ctx, "sched: another started task reported a PR or branch the store does not name")
		return startedHolder{}, false, nil
	}
	for _, b := range slices.Sorted(maps.Keys(names.branches)) {
		if b != tree.Branch {
			s.logFor(p.Name, t.ID, "").WarnContext(ctx, "sched: another started task has a branch that is not its worktree's",
				"named", b, "source", names.branches[b], "worktree", tree.Branch)
			return startedHolder{}, false, nil
		}
	}
	return startedHolder{tree: tree, prs: slices.Sorted(maps.Keys(names.prs))}, true, nil
}

// nameEvents lists the events of task id that may name a branch or PR of it, in append order.
func (s *Scheduler) nameEvents(ctx context.Context, id model.TaskID) ([]model.Event, error) {
	var out []model.Event
	for _, typ := range []model.EventType{model.EventProgress, model.EventTaskState, model.EventLateResult,
		model.EventResultReported} {
		evs, err := s.d.Store.TaskEventsOfType(ctx, id, typ)
		if err != nil {
			return nil, fmt.Errorf("sched: read the reports of %s: %w", id, err)
		}
		out = append(out, evs...)
	}
	slices.SortFunc(out, func(a, b model.Event) int { return cmp.Compare(a.Seq, b.Seq) })
	return out, nil
}

// taskNames is every branch and PR the store names for a task; a branch has the source that named it.
type taskNames struct {
	branches map[string]string
	prs      map[int]bool
}

// add takes branch and pr of source; "" and 0 name nothing. It reports whether there was a name.
func (n taskNames) add(source, branch string, pr int) bool {
	if branch != "" {
		n.branches[branch] = source
	}
	if pr > 0 {
		n.prs[pr] = true
	}
	return branch != "" || pr > 0
}

// rowNames collects the names of t from its rows: the task, its open local branches, each run and its result; results
// are the runs whose result names something.
func rowNames(t model.Task, runs []model.Run, open []model.Resource) (names taskNames, results map[model.RunID]bool) {
	names = taskNames{branches: map[string]string{}, prs: map[int]bool{}}
	names.add("task", t.Branch, t.PR)
	for _, r := range open {
		if r.TaskID == t.ID && r.Kind == model.ResourceLocalBranch {
			_, branch, _ := strings.Cut(r.Locator, branchSep)
			names.add("local branch", branch, 0)
		}
	}
	results = map[model.RunID]bool{}
	for _, r := range runs {
		names.add("run", r.Branch, 0)
		if r.Result != nil {
			results[r.ID] = names.add("result", r.Result.Branch, r.Result.PR)
		}
	}
	return names, results
}

// namesOf collects the names of t from all their sources: its rows, each report event, also of a late or overwritten
// report, and each head the owner was asked to adopt. It is false when a report's PR or branch is not stored (SCENARIOS
// SC-51, SC-53).
func namesOf(t model.Task, runs []model.Run, evs []model.Event, open []model.Resource) (taskNames, bool) {
	names, results := rowNames(t, runs, open)
	// refused runs were sent back for the PR description; unnamed ones have a report event written before its attrs.
	named, refused, unnamed := map[model.RunID]bool{}, map[model.RunID]bool{}, map[model.RunID]bool{}
	for _, ev := range evs {
		switch ev.Type {
		case model.EventProgress:
			if ev.Attrs[model.AttrDescriptionRefused] != "" {
				refused[ev.RunID] = true
			}
			continue
		case model.EventTaskState:
			names.add("adopt question", ev.Attrs[model.AttrAdoptBranch], attrPR(ev, model.AttrAdoptPR))
			continue
		}
		if unnamed[ev.RunID] {
			return taskNames{}, false // the result of the run may be this later report's
		}
		if names.add("report", ev.Attrs[model.AttrBranch], attrPR(ev, model.AttrPR)) {
			named[ev.RunID] = true
		} else if namesWork(model.ResultKind(ev.Detail)) && !named[ev.RunID] {
			unnamed[ev.RunID] = true
		}
		if ev.Detail == string(model.ResultDonePR) {
			delete(refused, ev.RunID)
		}
	}
	for id := range unnamed {
		if !results[id] {
			return taskNames{}, false
		}
	}
	return names, len(refused) == 0
}

// namesWork reports whether a result of kind k names a PR or a branch.
func namesWork(k model.ResultKind) bool {
	return k == model.ResultDonePR || k == model.ResultPushed || k == model.ResultCommitted
}

// attrPR is the PR number under key of ev, 0 for none; the store checked it is a number.
func attrPR(ev model.Event, key string) int {
	n, err := strconv.Atoi(ev.Attrs[key])
	if err != nil {
		return 0
	}
	return n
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

// holderDiff is the branch diff of h once the forge names that branch, at the head origin has, as the head of each of
// its PRs (SCENARIOS SC-51, SC-53).
func (s *Scheduler) holderDiff(ctx context.Context, p config.Project, h startedHolder) ([]string, error) {
	dr, ok := s.d.Branches.(HolderDiffReader)
	if !ok {
		return nil, errNoDiffReader
	}
	diff, err := dr.BranchFiles(ctx, p, h.tree.Path, h.tree.Branch)
	if err != nil {
		return nil, err
	}
	for _, pr := range h.prs {
		if s.d.PRs == nil {
			return nil, ErrNoPRView
		}
		view, err := s.d.PRs.PRView(ctx, p, pr)
		if err != nil {
			return nil, fmt.Errorf("sched: read the head of #%d: %w", pr, err)
		}
		if view.Fork || view.HeadBranch != h.tree.Branch || view.HeadSHA == "" || view.HeadSHA != diff.Pushed {
			return nil, fmt.Errorf("%w: #%d heads %q at %q (fork %t), want %q at %q", errHolderPR, pr, view.HeadBranch,
				view.HeadSHA, view.Fork, h.tree.Branch, diff.Pushed)
		}
	}
	return diff.Files, nil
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
