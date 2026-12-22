package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// OpenBranchDetail leads the question of a pushed branch whose PR the forge could not open.
const OpenBranchDetail = "open PR for pushed branch "

// BranchOpener opens, or reuses, the PR of a branch pushed to a project's repository.
type BranchOpener interface {
	// OpenBranch returns the PR number of branch against p's base; reused says an open PR already existed.
	OpenBranch(ctx context.Context, p config.Project, branch string) (number int, reused bool, err error)
}

// opensBranch reports whether a pushed report of p is answered by opening the PR: a Gitea worker has no forge
// access (SCENARIOS GT-1).
func (s *Scheduler) opensBranch(p config.Project) bool {
	return s.d.Opener != nil && s.d.Config.Forges[p.Forge].Kind == config.ForgeGitea
}

// openPushed opens the PR of the branch a Gitea worker pushed in the background, then goes on as for done_pr.
func (s *Scheduler) openPushed(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		pr, _, err := s.d.Opener.OpenBranch(ctx, p, res.Branch)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			if err == nil {
				err = s.clashHold(ctx, p, task, run, pr, func(cur model.Run) error { return s.checkHead(ctx, p, cur, pr) })
			} else {
				err = s.askOwnerWith(ctx, p, run, model.StopTransient, fixedDetail(fmt.Sprintf("%s%s: %v", OpenBranchDetail, res.Branch, err)))
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: open the PR of %s of %s: %w", res.Branch, run.TaskID, err))
			}
		})
	})
	return nil
}
