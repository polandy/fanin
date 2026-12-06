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
func (s *Scheduler) nudgesOf(ctx context.Context, id model.TaskID, name prompt.Name) (int, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventWorkerNudged && ev.Detail == string(name) {
			n++
		}
	}
	return n, nil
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

// staleConflict reads the PR again and reports a conflict that is not confirmed: the forge no longer says
// CONFLICTING (it recomputes lazily), or the branch already holds the base head. Without a gate forge or a
// BaseContainers the forge's answer alone decides.
func (s *Scheduler) staleConflict(ctx context.Context, p config.Project, run model.Run, pr int) (bool, error) {
	if s.d.Gates == nil {
		return false, nil
	}
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return false, err
	}
	fresh, err := r.PR(ctx, target.Repo, target.Number)
	if err != nil {
		return false, fmt.Errorf("sched: read #%d again: %w", pr, err)
	}
	if fresh.Mergeable != forge.MergeableConflicted {
		return true, nil
	}
	bc, ok := s.d.Branches.(BaseContainers)
	if !ok {
		return false, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	tree, hasTree := WorktreeOf(p, task, run.Hint)
	if !hasTree {
		return false, nil
	}
	return bc.ContainsBase(ctx, p, tree, fresh.HeadBranch)
}
