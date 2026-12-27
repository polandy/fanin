package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/sched"
)

// ActiveRuns returns the pull_request runs of head that have not ended; none when head is no longer the head of PR
// pr or p's forge cannot cancel, list and rerun runs (SCENARIOS GH-121, GH-122).
func (f *forges) ActiveRuns(ctx context.Context, p config.Project, pr int, head string) ([]forge.RunAttempt,
	error) {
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
	var active []forge.RunAttempt
	for _, r := range runs {
		if !r.Done && r.Event == forge.EventPullRequest && r.Branch != p.Base {
			active = append(active, forge.RunAttempt{ID: r.ID, Attempt: r.Attempt})
		}
	}
	if len(active) == 0 {
		return nil, nil
	}
	cur, err := client.PR(ctx, repo, pr)
	if err != nil || cur.HeadSHA != head {
		return nil, err
	}
	return active, nil
}

// CancelRun cancels one workflow run of p's repo and reports whether the forge accepted it; a run that has ended is no
// error and not accepted (SCENARIOS GH-121, GH-124).
func (f *forges) CancelRun(ctx context.Context, p config.Project, id int64) (bool, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return false, err
	}
	rc, ok := client.(forge.RunCanceler)
	if !ok {
		return false, fmt.Errorf("%w: forge %q of %s cannot cancel workflow runs", forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return false, err
	}
	return rc.CancelRun(ctx, repo, id)
}

// RerunCancelled reruns those of stopped that only the cancel sent at stop ended on head and returns them; done is
// false, and nothing is rerun, while one of them has not ended (SCENARIOS GH-123).
func (f *forges) RerunCancelled(ctx context.Context, p config.Project, head string, stopped []forge.RunAttempt,
	stop time.Time) (rerun sched.CIRerun, done bool, err error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return sched.CIRerun{}, false, err
	}
	rl, canList := client.(forge.RunLister)
	re, canRerun := client.(forge.Rerunner)
	if !canList || !canRerun {
		return sched.CIRerun{}, false, fmt.Errorf("%w: forge %q of %s cannot rerun workflow runs",
			forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return sched.CIRerun{}, false, err
	}
	runs, err := rl.HeadRuns(ctx, repo, head)
	if err != nil {
		return sched.CIRerun{}, false, err
	}
	if rerun, done, err = endedByCancel(ctx, rl, repo, head, runs, stopped, stop); err != nil || !done {
		return sched.CIRerun{}, false, err
	}
	for _, id := range rerun.Runs {
		if err := re.Rerun(ctx, repo, id); err != nil {
			return sched.CIRerun{}, false, err
		}
	}
	return rerun, true, nil
}

// endedByCancel returns those of stopped among the runs on head that only the cancel sent at stop ended, and when the
// last of them ended; done is false while one of them has not ended. A run with a job that ended by itself, failed or
// cancelled, or with a later attempt is none (SCENARIOS GH-123, GH-124).
func endedByCancel(ctx context.Context, rl forge.RunLister, repo, head string, runs []forge.WorkflowRun,
	stopped []forge.RunAttempt, stop time.Time) (cut sched.CIRerun, done bool, err error) {
	var cancelled []forge.RunAttempt
	for _, s := range stopped {
		i := slices.IndexFunc(runs, func(r forge.WorkflowRun) bool { return r.ID == s.ID })
		if i < 0 {
			return sched.CIRerun{}, false, fmt.Errorf("%w: run %d of %s is not among the runs on %s", forge.ErrNotFound, s.ID,
				repo, head)
		}
		if !runs[i].Done {
			return sched.CIRerun{}, false, nil
		}
		if runs[i].Cancelled || runs[i].Failed {
			cancelled = append(cancelled, s)
		}
	}
	for _, s := range cancelled {
		byCancel, ended, err := rl.RunCutShort(ctx, repo, s, stop)
		if err != nil {
			return sched.CIRerun{}, false, err
		}
		if !byCancel {
			continue
		}
		cut.Runs = append(cut.Runs, s.ID)
		if ended.After(cut.Ended) {
			cut.Ended = ended
		}
	}
	return cut, true, nil
}
