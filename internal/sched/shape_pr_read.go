package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// nudgesOf counts the nudges called name the task got over all its runs.
func (s *GateControl) nudgesOf(ctx context.Context, id model.TaskID, name prompt.Name) (int, error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("sched: read the facts of %s: %w", id, err)
	}
	return f.Nudges[string(name)], nil
}

// headReader answers the gate's first PR read with the head the scheduler already read.
type headReader struct {
	gate.Reader
	head *forge.PR
}

func (h *headReader) PR(ctx context.Context, repo string, n int) (forge.PR, error) {
	if h.head != nil {
		pr := *h.head
		h.head = nil
		return pr, nil
	}
	return h.Reader.PR(ctx, repo, n)
}

// File forwards the repo file read, so the gate still reads the owner-path list (QL-16).
func (h *headReader) File(ctx context.Context, repo, ref, p string) ([]byte, error) {
	return readFile(ctx, h.Reader, repo, ref, p)
}

// readFile reads p at ref through r; a forge that cannot read repo files is an error wrapping gate.ErrUnreadable.
func readFile(ctx context.Context, r gate.Reader, repo, ref, p string) ([]byte, error) {
	fr, ok := r.(forge.FileReader)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot read repo files", gate.ErrUnreadable, repo)
	}
	return fr.File(ctx, repo, ref, p)
}

// Patches forwards the diff read to the wrapped reader, so the guard still sees a forge that offers diffs.
func (h *headReader) Patches(ctx context.Context, repo string, n int) ([]forge.FilePatch, error) {
	p, ok := h.Reader.(forge.Patches)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot read PR diffs", gate.ErrUnreadable, repo)
	}
	return p.Patches(ctx, repo, n)
}

// Runs forwards the workflow run read; a forge without runs reports none, as gate.Read does for it.
func (h *headReader) Runs(ctx context.Context, repo, sha string) (forge.RunState, error) {
	r, ok := h.Reader.(forge.RunReader)
	if !ok {
		return forge.RunState{}, nil
	}
	return r.Runs(ctx, repo, sha)
}

// issueRef is the issue a result filed, by URL or number.
func issueRef(res model.Result) string {
	if res.IssueURL != "" {
		return res.IssueURL
	}
	return "#" + strconv.Itoa(res.Issue)
}

// staleConflict reports whether the conflict of PR pr is not confirmed by rereadConflict; without a gate forge the
// gate's answer stands.
func (s *GateControl) staleConflict(ctx context.Context, p config.Project, run model.Run, pr int) (bool, error) {
	if s.d.Gates == nil {
		return false, nil
	}
	_, stale, err := s.rereadConflict(ctx, p, run, pr)
	return stale, err
}

// rereadConflict reads the PR again; its conflict is stale when the forge no longer says CONFLICTING (it recomputes
// lazily) or the branch already holds the base head. Without a BaseContainers the forge's answer alone decides.
func (s *GateControl) rereadConflict(ctx context.Context, p config.Project, run model.Run, pr int) (fresh forge.PR,
	stale bool, err error) {
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return fresh, false, err
	}
	if fresh, err = r.PR(ctx, target.Repo, target.Number); err != nil {
		return fresh, false, fmt.Errorf("sched: read #%d again: %w", pr, err)
	}
	if fresh.Mergeable != forge.MergeableConflicted {
		return fresh, true, nil
	}
	bc, ok := s.d.Branches.(BaseContainers)
	if !ok {
		return fresh, false, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fresh, false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	tree, hasTree, err := s.host.treeFor(ctx, p, task, run.Hint)
	if err != nil || !hasTree {
		return fresh, false, err
	}
	stale, err = bc.ContainsBase(ctx, p, tree.Path, fresh.HeadBranch)
	return fresh, stale, err
}
