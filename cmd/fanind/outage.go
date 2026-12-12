package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// StatusTimeout bounds one read of a forge's public status page (SCENARIOS GH-56).
const StatusTimeout = 30 * time.Second

// Health reads the component of p's forge on its public status page (SCENARIOS GH-56).
func (f *forges) Health(ctx context.Context, p config.Project) (forge.Health, error) {
	gh := p.Gate.GitHub
	return forge.HealthReader{Client: &http.Client{Timeout: StatusTimeout}}.Read(ctx, gh.StatusURL, gh.StatusComponent)
}

// Rerun reruns the runs on head of p's repo that ended in startup_failure and returns their ids (SCENARIOS GH-56).
func (f *forges) Rerun(ctx context.Context, p config.Project, head string) ([]int64, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	rr, ok := client.(forge.RunReader)
	re, canRerun := client.(forge.Rerunner)
	if !ok || !canRerun {
		return nil, fmt.Errorf("%w: forge %q of %s cannot rerun workflow runs", forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	st, err := rr.Runs(ctx, repo, head)
	if err != nil {
		return nil, err
	}
	for _, id := range st.StartupFailed {
		if err := re.Rerun(ctx, repo, id); err != nil {
			return nil, err
		}
	}
	return st.StartupFailed, nil
}

// RerunFailed reruns the failed jobs of the failed runs on head of p's repo and returns their ids; a head without a
// failed run is an error, so a flaky triage never counts a rerun that did not happen (SCENARIOS TR-3).
func (f *forges) RerunFailed(ctx context.Context, p config.Project, head string) ([]int64, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	rr, ok := client.(forge.RunReader)
	re, canRerun := client.(forge.FailedRerunner)
	if !ok || !canRerun {
		return nil, fmt.Errorf("%w: forge %q of %s cannot rerun failed jobs", forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	st, err := rr.Runs(ctx, repo, head)
	if err != nil {
		return nil, err
	}
	if len(st.Failed) == 0 {
		return nil, fmt.Errorf("%w: no failed run on %s in %s to rerun", forge.ErrNotFound, head, repo)
	}
	for _, id := range st.Failed {
		if err := re.RerunFailed(ctx, repo, id); err != nil {
			return nil, err
		}
	}
	return st.Failed, nil
}
