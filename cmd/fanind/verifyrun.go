package main

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
)

// evidenceDir is the directory of a run's verify evidence below its run directory; each attempt has its own below it.
const evidenceDir = "evidence"

// verifyRuns is the scheduler's verify seam: verify.Verifier with the project's verify_run settings (SCENARIOS VF-10).
type verifyRuns struct {
	forges  *forges
	rt      *headless.Runtime
	runner  runtime.Runner
	events  storeEvents
	locks   verify.Locks
	runsDir string
}

var _ sched.PRVerifier = (*verifyRuns)(nil)

// newVerifyRuns returns the verifier; st books each run's token usage and holds the project lock, runsDir holds the
// evidence of each run.
func newVerifyRuns(f *forges, runner runtime.Runner, st *store.Store, runsDir string) *verifyRuns {
	return &verifyRuns{forges: f, rt: headless.New(runner), runner: runner, events: storeEvents{st: st}, locks: st,
		runsDir: runsDir}
}

// Verify runs the verify skill against head of PR pr of p and posts fanin/verify on it.
func (v *verifyRuns) Verify(ctx context.Context, p config.Project, run model.Run, pr int,
	head string) (sched.VerifyOutcome, error) {
	if p.VerifyRun == nil {
		return sched.VerifyOutcome{}, fmt.Errorf("%w: project %s has no verify_run; add it or post fanin/verify on PR #%d by hand",
			runtime.ErrInvalidSpec, p.Name, pr)
	}
	client, _, err := v.forges.res.For(p.Name)
	if err != nil {
		return sched.VerifyOutcome{}, fmt.Errorf("fanind: forge of project %s for the verify of PR #%d: %w", p.Name, pr, err)
	}
	f, ok := client.(verify.Forge)
	if !ok {
		return sched.VerifyOutcome{}, fmt.Errorf("%w: the forge of project %s cannot post statuses; verify PR #%d by hand",
			runtime.ErrInvalidSpec, p.Name, pr)
	}
	repo, err := v.forges.repo(ctx, p)
	if err != nil {
		return sched.VerifyOutcome{}, fmt.Errorf("fanind: repo of project %s for the verify of PR #%d: %w", p.Name, pr, err)
	}
	cfg := verify.Config{Skill: p.VerifyRun.Skill, Model: p.VerifyRun.Model, Timeout: p.VerifyRun.Timeout.Std()}
	dir, err := v.attemptDir(run.ID)
	if err != nil {
		return sched.VerifyOutcome{}, err
	}
	vr := verify.NewVerifier(v.rt, v.runner, f, v.events, v.locks, cfg).WithFormal(verify.FormalDeps{
		Timeout: p.FormalVerify.Timeout.Std(), Store: v.events, Maintenance: verify.NoMaintenance{}})
	res, err := vr.Verify(ctx, verify.Request{
		Project: p.Name, TaskID: run.TaskID, RunID: run.ID, Repo: repo, Number: pr, Head: head, Dir: p.Path,
		Evidence: dir})
	if err != nil {
		return sched.VerifyOutcome{}, fmt.Errorf("fanind: verify PR #%d of project %s: %w", pr, p.Name, err)
	}
	return sched.VerifyOutcome{Head: res.HeadSHA, Verdict: res.Verdict, Reasons: res.Reasons, Features: res.Features,
		Evidence: dir}, nil
}

// attemptDir creates the evidence directory of the next verify attempt of run (SCENARIOS VF-49).
func (v *verifyRuns) attemptDir(run model.RunID) (string, error) {
	dir, err := verify.NewAttempt(filepath.Join(v.runsDir, string(run), evidenceDir))
	if err != nil {
		return "", fmt.Errorf("fanind: verify attempt of run %s: %w", run, err)
	}
	return dir, nil
}
