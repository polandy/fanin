package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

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

// startedHolder is a started task as a widening weighs it: with globs set it holds every file its globs name, else what
// the diff of the branch of tree says once each of prs is on that branch.
type startedHolder struct {
	globs bool
	tree  worktree.Tree
	prs   []int
}

func (h startedHolder) same(o startedHolder) bool {
	return h.globs == o.globs && h.tree == o.tree && slices.Equal(h.prs, o.prs)
}

// startedHolders lists the other started tasks that cover a file of files only by a glob or directory; one that holder
// does not answer is left out, which refuses the widening (SCENARIOS SC-44, SC-50).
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

// holder is the started task t as a widening weighs it; false without a worktree, or when its run or result names
// another branch than the worktree's (SCENARIOS SC-50, SC-53, SC-54).
func (s *Scheduler) holder(ctx context.Context, p config.Project, t model.Task, runs []model.Run) (
	startedHolder, bool, error) {
	clean, err := s.cleanReports(ctx, t.ID, runs)
	if err != nil || !clean {
		return startedHolder{globs: true}, true, err
	}
	run := runs[0]
	tree, ok, err := s.treeFor(ctx, p, t, run.Hint)
	if err != nil || !ok {
		return startedHolder{}, false, err
	}
	res := model.Result{}
	if run.Result != nil {
		res = *run.Result
	}
	for _, b := range []string{run.Branch, res.Branch} {
		if b != "" && b != tree.Branch {
			s.logFor(p.Name, t.ID, run.ID).WarnContext(ctx, "sched: another started task has a branch that is not its worktree's",
				"named", b, "worktree", tree.Branch)
			return startedHolder{}, false, nil
		}
	}
	prs := slices.DeleteFunc([]int{t.PR, res.PR}, func(pr int) bool { return pr <= 0 })
	slices.Sort(prs)
	return startedHolder{tree: tree, prs: slices.Compact(prs)}, true, nil
}

// cleanReports reports whether the diff of task id can stand for its work: it has one run, live or succeeded, that
// reported nothing or had exactly one result accepted, a done_pr, with no late or dropped report (SCENARIOS SC-54).
func (s *Scheduler) cleanReports(ctx context.Context, id model.TaskID, runs []model.Run) (bool, error) {
	if len(runs) != 1 || runs[0].State.Terminal() && runs[0].State != model.RunSucceeded {
		return false, nil
	}
	accepted := 0
	if res := runs[0].Result; res != nil {
		if res.Kind != model.ResultDonePR || res.PR <= 0 {
			return false, nil
		}
		accepted = 1
	}
	for _, typ := range []model.EventType{model.EventResultReported, model.EventLateResult, model.EventProgress,
		model.EventSuppressed} {
		evs, err := s.d.Store.TaskEventsOfType(ctx, id, typ)
		if err != nil {
			return false, fmt.Errorf("sched: read the reports of %s: %w", id, err)
		}
		if typ == model.EventResultReported {
			if len(evs) != accepted {
				return false, nil
			}
			continue
		}
		if slices.ContainsFunc(evs, lostReport) {
			return false, nil
		}
	}
	return true, nil
}

// lostReport reports whether ev is a report besides the accepted one: a late one, a dropped or refused one, or progress
// events the write budget dropped, which may have noted one.
func lostReport(ev model.Event) bool {
	return ev.Type == model.EventLateResult || ev.Attrs[model.AttrReportDropped] != "" ||
		ev.Attrs[model.AttrDescriptionRefused] != "" || ev.Attrs[model.AttrSuppressedType] == string(model.EventProgress)
}

// holderDiffs is what each holder holds of files: all of them by its globs, or its branch diff when its PRs are on that
// branch; one that cannot be read or has another PR is logged and left out, which refuses the widening (SCENARIOS SC-44,
// SC-51, SC-54). Call it off the loop.
func (s *Scheduler) holderDiffs(ctx context.Context, log *slog.Logger, p config.Project, files []string,
	holders map[model.TaskID]startedHolder) map[model.TaskID][]string {
	if holders == nil {
		return nil
	}
	diffs := map[model.TaskID][]string{}
	for id, h := range holders {
		if h.globs {
			diffs[id] = files
			continue
		}
		changed, err := s.holderDiff(ctx, p, h)
		if err != nil {
			log.WarnContext(ctx, "sched: branch diff of another started task unreadable", "holder", id, "err", err)
			continue
		}
		diffs[id] = changed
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

// sameHolders is diffs without the holders whose worktree, PRs or report state changed since read (SCENARIOS
// SC-51, SC-54).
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
