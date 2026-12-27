package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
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

// RerunCancelled reads every run of st again and reruns those that only an accepted cancel ended; done is false, and
// nothing is rerun, while one of them has not ended (SCENARIOS GH-123, GH-124).
func (f *forges) RerunCancelled(ctx context.Context, p config.Project, st gate.StoppedCI) (rerun sched.CIRerun,
	done bool, err error) {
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
	runs, err := rl.HeadRuns(ctx, repo, st.Head)
	if err != nil {
		return sched.CIRerun{}, false, err
	}
	if rerun, done, err = endedByCancel(ctx, rl, repo, runs, st); err != nil || !done {
		return sched.CIRerun{}, false, err
	}
	for _, id := range rerun.Runs {
		if err := re.Rerun(ctx, repo, id); err != nil {
			return sched.CIRerun{}, false, err
		}
	}
	return rerun, true, nil
}

// endedByCancel sorts the runs of st among the runs on its head: to run again are those that only an accepted cancel
// ended, Lost every other one that ended cancelled, and with a Lost one nothing runs again. A run in neither ended by
// itself. done is false while one has not ended (SCENARIOS GH-123, GH-124).
func endedByCancel(ctx context.Context, rl forge.RunLister, repo string, runs []forge.WorkflowRun,
	st gate.StoppedCI) (cut sched.CIRerun, done bool, err error) {
	var cancelled []forge.RunAttempt
	for _, s := range st.All {
		run, err := listed(runs, s, repo, st.Head)
		if err != nil || !run.Done {
			return sched.CIRerun{}, false, err
		}
		if run.Cancelled || run.Failed {
			cancelled = append(cancelled, s)
		}
	}
	for _, s := range cancelled {
		end, err := rl.RunEnd(ctx, repo, s, st.At)
		if err != nil {
			return sched.CIRerun{}, false, err
		}
		if !end.Cut || !slices.Contains(st.Runs, s) {
			if end.Cancelled {
				cut.Lost = append(cut.Lost, s.ID)
			}
			continue
		}
		cut.Runs = append(cut.Runs, s.ID)
		if end.Ended.After(cut.Ended) {
			cut.Ended = end.Ended
		}
	}
	if len(cut.Lost) > 0 {
		return sched.CIRerun{Lost: cut.Lost}, true, nil
	}
	return cut, true, nil
}

// listed is run s among the runs on head; a missing one, or one at an attempt before s, is an error.
func listed(runs []forge.WorkflowRun, s forge.RunAttempt, repo, head string) (forge.WorkflowRun, error) {
	i := slices.IndexFunc(runs, func(r forge.WorkflowRun) bool { return r.ID == s.ID })
	if i < 0 {
		return forge.WorkflowRun{}, fmt.Errorf("%w: run %d of %s is not among the runs on %s", forge.ErrNotFound, s.ID,
			repo, head)
	}
	if runs[i].Attempt < s.Attempt {
		return forge.WorkflowRun{}, fmt.Errorf("%w: run %d of %s is listed at attempt %d, stopped at %d",
			forge.ErrUnreadable, s.ID, repo, runs[i].Attempt, s.Attempt)
	}
	return runs[i], nil
}
