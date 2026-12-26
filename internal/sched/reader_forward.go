package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// The wrappers keep every optional forge interface the gate asserts on its reader.
var (
	_ forge.Patches       = (*ciTap)(nil)
	_ forge.FileReader    = (*ciTap)(nil)
	_ forge.BaseSync      = (*ciTap)(nil)
	_ forge.AddedFiles    = (*ciTap)(nil)
	_ forge.MergeBases    = (*ciTap)(nil)
	_ forge.CompleteFiles = (*ciTap)(nil)
	_ forge.Patches       = (*headReader)(nil)
	_ forge.FileReader    = (*headReader)(nil)
	_ forge.BaseSync      = (*headReader)(nil)
	_ forge.AddedFiles    = (*headReader)(nil)
	_ forge.MergeBases    = (*headReader)(nil)
	_ forge.CompleteFiles = (*headReader)(nil)
)

// baseAhead reads what base has beyond head through r; a forge that cannot compare is an error wrapping gate.ErrUnreadable.
func baseAhead(ctx context.Context, r gate.Reader, repo, base, head string) (forge.BaseDiff, error) {
	bs, ok := r.(forge.BaseSync)
	if !ok {
		return forge.BaseDiff{}, fmt.Errorf("%w: the forge of %s cannot compare a head with its base", gate.ErrUnreadable, repo)
	}
	return bs.BaseAhead(ctx, repo, base, head)
}

// updateBranch merges the base into the PR branch through r; a forge that cannot is an error wrapping gate.ErrUnreadable.
func updateBranch(ctx context.Context, r gate.Reader, repo string, n int, head string) (string, error) {
	bs, ok := r.(forge.BaseSync)
	if !ok {
		return "", fmt.Errorf("%w: the forge of %s cannot update a branch", gate.ErrUnreadable, repo)
	}
	return bs.UpdateBranch(ctx, repo, n, head)
}

// addedFiles lists the paths the PR adds through r; a forge that cannot is an error wrapping gate.ErrUnreadable.
func addedFiles(ctx context.Context, r gate.Reader, repo string, n int) ([]string, error) {
	af, ok := r.(forge.AddedFiles)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot list the files a PR adds", gate.ErrUnreadable, repo)
	}
	return af.AddedFiles(ctx, repo, n)
}

// mergeBase names the PR's merge base through r; a forge that cannot is an error wrapping gate.ErrUnreadable.
func mergeBase(ctx context.Context, r gate.Reader, repo string, n int, head string) (string, error) {
	mb, ok := r.(forge.MergeBases)
	if !ok {
		return "", fmt.Errorf("%w: the forge of %s cannot name the merge base of a PR", gate.ErrUnreadable, repo)
	}
	return mb.MergeBase(ctx, repo, n, head)
}

// BaseAhead forwards the base compare, so the series guard still sees a forge that offers it.
func (c *ciTap) BaseAhead(ctx context.Context, repo, base, head string) (forge.BaseDiff, error) {
	return baseAhead(ctx, c.Reader, repo, base, head)
}

// UpdateBranch forwards the branch update that goes with the base compare.
func (c *ciTap) UpdateBranch(ctx context.Context, repo string, n int, head string) (string, error) {
	return updateBranch(ctx, c.Reader, repo, n, head)
}

// AddedFiles forwards the added-path read of the series guard.
func (c *ciTap) AddedFiles(ctx context.Context, repo string, n int) ([]string, error) {
	return addedFiles(ctx, c.Reader, repo, n)
}

// BaseAhead forwards the base compare, so the series guard still sees a forge that offers it.
func (h *headReader) BaseAhead(ctx context.Context, repo, base, head string) (forge.BaseDiff, error) {
	return baseAhead(ctx, h.Reader, repo, base, head)
}

// UpdateBranch forwards the branch update that goes with the base compare.
func (h *headReader) UpdateBranch(ctx context.Context, repo string, n int, head string) (string, error) {
	return updateBranch(ctx, h.Reader, repo, n, head)
}

// AddedFiles forwards the added-path read of the series guard.
func (h *headReader) AddedFiles(ctx context.Context, repo string, n int) ([]string, error) {
	return addedFiles(ctx, h.Reader, repo, n)
}

// MergeBase forwards the merge base read of the quality guard.
func (c *ciTap) MergeBase(ctx context.Context, repo string, n int, head string) (string, error) {
	return mergeBase(ctx, c.Reader, repo, n, head)
}

// MergeBase forwards the merge base read of the quality guard.
func (h *headReader) MergeBase(ctx context.Context, repo string, n int, head string) (string, error) {
	return mergeBase(ctx, h.Reader, repo, n, head)
}

// completeFiles lists the PR's changed files through r; a forge that cannot is an error wrapping gate.ErrUnreadable.
func completeFiles(ctx context.Context, r gate.Reader, repo string, n int) ([]forge.FileChange, error) {
	cf, ok := r.(forge.CompleteFiles)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot list the changed files with their status", gate.ErrUnreadable, repo)
	}
	return cf.CompleteFiles(ctx, repo, n)
}

// CompleteFiles forwards the file list the gate reads for a large diff and the learn rule.
func (c *ciTap) CompleteFiles(ctx context.Context, repo string, n int) ([]forge.FileChange, error) {
	return completeFiles(ctx, c.Reader, repo, n)
}

// CompleteFiles forwards the file list the gate reads for a large diff and the learn rule.
func (h *headReader) CompleteFiles(ctx context.Context, repo string, n int) ([]forge.FileChange, error) {
	return completeFiles(ctx, h.Reader, repo, n)
}
