package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// reviews is the scheduler's review seam: review.Reviewer with the project's review settings on its GitHub forge,
// in the project's checkout (SCENARIOS OC-3).
type reviews struct {
	forges *forges
	rt     *headless.Runtime
	runner runtime.Runner
	events review.Events
	st     *store.Store
}

var _ sched.PRReviewer = (*reviews)(nil)

// newReviews returns the reviewer; st records each review's token usage.
func newReviews(f *forges, runner runtime.Runner, clk clock.Clock, log *slog.Logger, st *store.Store) *reviews {
	return &reviews{forges: f, rt: headless.New(runner), runner: runner, events: storeEvents{st}, st: st}
}

// Review reviews the head of PR pr of p and posts fanin/review on it; it returns the head it reviewed.
func (r *reviews) Review(ctx context.Context, p config.Project, run model.Run, pr int,
	head, since string) (sched.ReviewOutcome, error) {
	client, kind, err := r.forges.res.For(p.Name)
	if err != nil {
		return sched.ReviewOutcome{}, fmt.Errorf("fanind: forge of project %s for the review of PR #%d: %w", p.Name, pr, err)
	}
	f, ok := client.(review.Forge)
	if kind != forge.KindGitHub || !ok {
		return sched.ReviewOutcome{}, fmt.Errorf("%w: project %s is on a %s forge; fanin reviews GitHub projects only, review its PR "+
			"#%d by hand", forge.ErrInvalidRequest, p.Name, kind, pr)
	}
	repo, err := r.forges.repo(ctx, p)
	if err != nil {
		return sched.ReviewOutcome{}, fmt.Errorf("fanind: repo of project %s for the review of PR #%d: %w", p.Name, pr, err)
	}
	cfg, err := reviewConfig(p)
	if err != nil {
		return sched.ReviewOutcome{}, err
	}
	waivers, err := taskWaivers(ctx, r.st, run.TaskID)
	if err != nil {
		return sched.ReviewOutcome{}, fmt.Errorf("fanind: owner waivers of %s for the review of PR #%d: %w", run.TaskID, pr, err)
	}
	ledger, err := prLedger(ctx, r.st, p.Name, pr)
	if err != nil {
		return sched.ReviewOutcome{}, fmt.Errorf("fanind: blocker ledger of PR #%d of project %s: %w", pr, p.Name, err)
	}
	res, err := review.New(r.rt, r.runner, f, r.events, cfg).Review(ctx, review.Request{Project: p.Name,
		TaskID: run.TaskID, RunID: run.ID, Repo: repo, Number: pr, Head: head, Since: since, Dir: p.Path, Claim: run.Result,
		Ledger: ledger, Waivers: waivers})
	if err != nil {
		return sched.ReviewOutcome{}, fmt.Errorf("fanind: review PR #%d of project %s: %w", pr, p.Name, err)
	}
	verdict := model.ReviewNotReady
	if res.Verdict == review.Ready {
		verdict = model.ReviewReady
	}
	return sched.ReviewOutcome{Head: res.HeadSHA, Verdict: verdict, Findings: res.Findings,
		Blockers: res.Blockers, Description: res.Description}, nil
}

// Clear removes the worktree of the review of PR pr of p a restart cut off and releases its resource (SCENARIOS
// RP-22).
func (r *reviews) Clear(ctx context.Context, p config.Project, pr int) error {
	wt := review.Worktree(p.Path, pr)
	if err := review.ClearWorktree(ctx, r.runner, p.Path, pr); err != nil {
		return fmt.Errorf("fanind: clear the review worktree of PR #%d of project %s: %w", pr, p.Name, err)
	}
	if err := r.events.ReleaseResourceAt(ctx, model.ResourceReviewWorktree, wt); err != nil {
		return fmt.Errorf("fanind: release the review worktree %s of project %s: %w", wt, p.Name, err)
	}
	return nil
}

// sweepReviews clears the review worktrees a stopped fanind left in each project's checkout (SCENARIOS OC-38); a
// failure only warns, since each review clears its own worktree path again.
func sweepReviews(ctx context.Context, projects []config.Project, runner runtime.Runner, log *slog.Logger) {
	for _, p := range projects {
		if err := review.Sweep(ctx, runner, p.Path); err != nil {
			log.Warn("fanind: leftover review worktrees stay; each review clears its own path", "project", p.Name,
				"err", err)
		}
	}
}

// reviewConfig maps the project's review settings and review_checks to the review's config.
func reviewConfig(p config.Project) (review.Config, error) {
	cfg := review.Config{Skill: p.ReviewSkill, Model: p.ReviewModel, Timeout: p.ReviewTimeout.Std(),
		SkipPaths: p.ReviewSkipPaths}
	for i, c := range p.ReviewChecks {
		if c.Kind != config.ReviewCheckRender {
			return review.Config{}, fmt.Errorf("%w: project %s review_checks[%d] has kind %q; use %s",
				runtime.ErrInvalidSpec, p.Name, i, c.Kind, config.ReviewCheckRender)
		}
		cfg.Render = append(cfg.Render, review.RenderCheck{Artifact: c.Artifact, Widths: c.Widths,
			MaxFiles: c.MaxFiles, MaxBytes: c.MaxBytes})
	}
	return cfg, nil
}

// storeEvents books each usage in its own transaction.
type storeEvents struct{ st *store.Store }

func (e storeEvents) RecordUsage(ctx context.Context, u model.TokenUsage) error {
	return e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.AddTokenUsage(ctx, u)
	})
}

// RegisterResource records a review worktree before its creation.
func (e storeEvents) RegisterResource(ctx context.Context, r model.Resource) error {
	return e.st.RegisterResource(ctx, r)
}

// ReleaseResourceAt marks a removed review worktree released.
func (e storeEvents) ReleaseResourceAt(ctx context.Context, kind model.ResourceKind, locator string) error {
	return e.st.ReleaseResourceAt(ctx, kind, locator)
}

// taskWaivers are the questions the owner answered on a task, oldest first; a question fanin closed itself and an
// open one waive nothing. A nil store has none.
func taskWaivers(ctx context.Context, st *store.Store, id model.TaskID) ([]review.Waiver, error) {
	if st == nil {
		return nil, nil
	}
	qs, err := st.TaskQuestions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read the questions of task %s: %w", id, err)
	}
	var ws []review.Waiver
	for _, q := range qs {
		if q.Answer != "" && (q.AnsweredBy == model.AnsweredByOwner || q.AnsweredBy == model.AnsweredByPane) {
			ws = append(ws, review.Waiver{Question: q.Question, Answer: q.Answer})
		}
	}
	return ws, nil
}

// prLedger is the blocker ledger of a PR from earlier rounds; a nil store has none.
func prLedger(ctx context.Context, st *store.Store, project string, pr int) ([]model.Blocker, error) {
	if st == nil {
		return nil, nil
	}
	l, _, err := st.BlockerLedger(ctx, project, pr)
	return l, err
}
