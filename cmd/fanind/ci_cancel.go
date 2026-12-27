package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// ActiveRuns returns the pull_request runs of head that have not ended; none when head is no longer the head of PR
// pr or p's forge cannot cancel, list and rerun runs (SCENARIOS GH-118, GH-119).
func (f *forges) ActiveRuns(ctx context.Context, p config.Project, pr int, head string) ([]int64, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	rl, canList := client.(forge.RunLister)
	_, canCancel := client.(forge.RunCanceler)
	_, canRerun := client.(forge.Rerunner)
	if !canList || !canCancel || !canRerun {
		return nil, nil
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	runs, err := rl.HeadRuns(ctx, repo, head)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, r := range runs {
		if !r.Done && r.Event == forge.EventPullRequest && r.Branch != p.Base {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	cur, err := client.PR(ctx, repo, pr)
	if err != nil || cur.HeadSHA != head {
		return nil, err
	}
	return ids, nil
}

// CancelRun cancels one workflow run of p's repo; a run that has ended is no error (SCENARIOS GH-118).
func (f *forges) CancelRun(ctx context.Context, p config.Project, id int64) error {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return err
	}
	rc, ok := client.(forge.RunCanceler)
	if !ok {
		return fmt.Errorf("%w: forge %q of %s cannot cancel workflow runs", forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return err
	}
	return rc.CancelRun(ctx, repo, id)
}

// RerunCancelled reruns those of ids that ended cancelled on head and returns them; done is false, and nothing is
// rerun, while one of ids has not ended (SCENARIOS GH-120).
func (f *forges) RerunCancelled(ctx context.Context, p config.Project, head string, ids []int64) (rerun []int64,
	done bool, err error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, false, err
	}
	rl, canList := client.(forge.RunLister)
	re, canRerun := client.(forge.Rerunner)
	if !canList || !canRerun {
		return nil, false, fmt.Errorf("%w: forge %q of %s cannot rerun workflow runs", forge.ErrInvalidRequest, p.Forge,
			p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, false, err
	}
	runs, err := rl.HeadRuns(ctx, repo, head)
	if err != nil {
		return nil, false, err
	}
	byID := map[int64]forge.WorkflowRun{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	for _, id := range ids {
		r, ok := byID[id]
		if !ok {
			return nil, false, fmt.Errorf("%w: run %d of %s is not among the runs on %s", forge.ErrNotFound, id, repo, head)
		}
		if !r.Done {
			return nil, false, nil
		}
		if r.Cancelled {
			rerun = append(rerun, id)
		}
	}
	for _, id := range rerun {
		if err := re.Rerun(ctx, repo, id); err != nil {
			return nil, false, err
		}
	}
	return rerun, true, nil
}
