package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// ResourceStore is the part of the store the Remover reads and writes; *store.Store is the real one.
type ResourceStore interface {
	OpenResources(ctx context.Context, project string) ([]model.Resource, error)
	ReleaseResource(ctx context.Context, id int64) error
}

// Remover is the reaper's removal for callers outside its pass: it removes a registered worktree, review worktree or
// local branch through the same code the pass uses and releases the row (SCENARIOS SW-12, SW-13).
type Remover struct {
	Trees ReapTrees
	Store ResourceStore
}

// Release removes the open resource of kind at locator and releases it; none registered is nil, a failure keeps the
// row open for the next reaper pass.
func (r Remover) Release(ctx context.Context, p config.Project, kind model.ResourceKind, locator string) error {
	if !isTreeKind(kind) {
		return fmt.Errorf("%w: %s %s is no worktree or branch", ErrBadLocator, kind, locator)
	}
	open, err := r.Store.OpenResources(ctx, p.Name)
	if err != nil {
		return fmt.Errorf("sched: read the open resources of %s: %w", p.Name, err)
	}
	for _, res := range open {
		if res.Kind == kind && res.Locator == locator {
			return r.release(ctx, p, res)
		}
	}
	return nil
}

// ReleaseTask removes the open worktrees of the task, then its local branches, and releases the rows. A worktree
// that stays, such as a dirty one, keeps its branch; the failures are joined (SCENARIOS SW-13).
func (r Remover) ReleaseTask(ctx context.Context, p config.Project, task model.TaskID) error {
	open, err := r.Store.OpenResources(ctx, p.Name)
	if err != nil {
		return fmt.Errorf("sched: read the open resources of %s: %w", p.Name, err)
	}
	var errs []error
	for _, kind := range []model.ResourceKind{model.ResourceWorktree, model.ResourceLocalBranch} {
		if kind == model.ResourceLocalBranch && len(errs) > 0 {
			break
		}
		for _, res := range open {
			if res.TaskID == task && res.Kind == kind {
				if err := r.release(ctx, p, res); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	return errors.Join(errs...)
}

func (r Remover) release(ctx context.Context, p config.Project, res model.Resource) error {
	if err := removeTree(ctx, r.Trees, p, res.Kind, res.Locator); err != nil {
		return fmt.Errorf("sched: remove the %s %s of project %s: %w", res.Kind, res.Locator, p.Name, err)
	}
	if err := r.Store.ReleaseResource(ctx, res.ID); err != nil {
		return fmt.Errorf("sched: release the %s %s of project %s: %w", res.Kind, res.Locator, p.Name, err)
	}
	return nil
}

func isTreeKind(k model.ResourceKind) bool {
	return k == model.ResourceWorktree || k == model.ResourceReviewWorktree || k == model.ResourceLocalBranch
}

// ReapTrigger asks the scheduler for a reaper pass now instead of at the next reconcile (SCENARIOS SW-16). A nil
// trigger never fires.
type ReapTrigger struct {
	ch chan struct{}
}

// NewReapTrigger returns a trigger nobody has pulled yet.
func NewReapTrigger() *ReapTrigger { return &ReapTrigger{ch: make(chan struct{}, 1)} }

// Request asks for one pass; requests made before the scheduler looks are one.
func (t *ReapTrigger) Request() {
	if t == nil {
		return
	}
	select {
	case t.ch <- struct{}{}:
	default:
	}
}

// C is signalled once per request burst.
func (t *ReapTrigger) C() <-chan struct{} {
	if t == nil {
		return nil
	}
	return t.ch
}
