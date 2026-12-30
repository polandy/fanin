package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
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
	// rm is the reaper's removal of a registered review worktree.
	rm treeReleaser
	// temp makes the run's temp directory; nil leaves the review fanind's TMPDIR.
	temp  sched.RunTemp
	clock clock.Clock
	log   *slog.Logger
}

// reviewTextsDir is the directory below the state directory that keeps the newest review text of each PR.
const reviewTextsDir = "reviews"

// treeReleaser removes a registered resource through the reaper's removal; sched.Remover is the real one.
type treeReleaser interface {
	Release(ctx context.Context, p config.Project, kind model.ResourceKind, locator string) error
}

var (
	_ sched.PRReviewer  = (*reviews)(nil)
	_ sched.FactChecker = (*reviews)(nil)
)

// newReviews returns the reviewer; st records each review's token usage and rm removes its leftover worktrees.
func newReviews(f *forges, runner runtime.Runner, clk clock.Clock, log *slog.Logger, st *store.Store,
	rm treeReleaser) *reviews {
	return &reviews{forges: f, rt: headless.New(runner), runner: runner, events: storeEvents{st: st, rm: rm}, st: st,
		rm: rm, clock: clk, log: log}
}

// Review reviews the head of PR pr of p and posts fanin/review on it; it returns the head it reviewed.
func (r *reviews) Review(ctx context.Context, p config.Project, run model.Run, pr int,
	head, since string) (sched.ReviewOutcome, error) {
	p, err := r.forges.control(p)
	if err != nil {
		return sched.ReviewOutcome{}, err
	}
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
	req, err := r.request(ctx, p, run, pr)
	if err != nil {
		return sched.ReviewOutcome{}, err
	}
	tmp, err := agentTemp(ctx, r.temp, run.ID)
	if err != nil {
		return sched.ReviewOutcome{}, err
	}
	if req.Scope, err = r.forges.outsideScope(ctx, r.st, p, run.TaskID, client, repo, pr, head); err != nil {
		return sched.ReviewOutcome{}, err
	}
	req.Repo, req.Head, req.Since, req.TempDir = repo, head, since, tmp
	res, err := review.New(r.rt, r.runner, f, r.events, cfg, review.WithClock(r.clock),
		review.WithTexts(r.forges.texts)).Review(ctx, req)
	if err != nil {
		return sched.ReviewOutcome{}, fmt.Errorf("fanind: review PR #%d of project %s: %w", pr, p.Name, err)
	}
	return outcomeOf(res), nil
}

// outcomeOf is the outcome the scheduler records for the review result res.
func outcomeOf(res review.Result) sched.ReviewOutcome {
	verdict := model.ReviewNotReady
	if res.Verdict == review.Ready {
		verdict = model.ReviewReady
	}
	return sched.ReviewOutcome{Head: res.HeadSHA, Verdict: verdict, Findings: res.Findings,
		Blockers: res.Blockers, Description: res.Description, Facts: res.Facts, Held: res.Held, Reading: readingOf(res)}
}

// readingOf is what res read, with the earlier head of a fix-diff, new-part or carried review.
func readingOf(res review.Result) sched.ReviewReading {
	return sched.ReviewReading{Kind: res.Kind, Earlier: cmp.Or(res.Since, res.ReviewedHead), Decisions: res.Decisions,
		Fallback: res.Fallback, Base: res.Base, MergeBase: res.MergeBase}
}

// request is the review request of PR pr of p with what the store holds for it.
func (r *reviews) request(ctx context.Context, p config.Project, run model.Run, pr int) (review.Request, error) {
	waivers, err := taskWaivers(ctx, r.st, run.TaskID)
	if err != nil {
		return review.Request{}, fmt.Errorf("fanind: owner waivers of %s for the review of PR #%d: %w", run.TaskID, pr, err)
	}
	decisions, err := taskDecisions(ctx, r.st, run.TaskID)
	if err != nil {
		return review.Request{}, fmt.Errorf("fanind: decisions of %s for the review of PR #%d: %w", run.TaskID, pr, err)
	}
	ledger, err := prLedger(ctx, r.st, p.Name, pr)
	if err != nil {
		return review.Request{}, fmt.Errorf("fanind: blocker ledger of PR #%d of project %s: %w", pr, p.Name, err)
	}
	round, history, err := reviewRound(ctx, r.st, run.TaskID)
	if err != nil {
		return review.Request{}, fmt.Errorf("fanind: review round of %s for PR #%d: %w", run.TaskID, pr, err)
	}
	var stopped gate.StoppedHeads
	if r.st != nil {
		if stopped, err = sched.StoppedCI(ctx, r.st, run.TaskID); err != nil {
			return review.Request{}, fmt.Errorf("fanind: stopped CI of %s for the review of PR #%d: %w", run.TaskID, pr, err)
		}
	}
	return review.Request{Project: p.Name, TaskID: run.TaskID, RunID: run.ID, Number: pr, Dir: p.Path,
		Claim: run.Result, Ledger: ledger, Round: round, History: history, Waivers: waivers, Decisions: decisions,
		Stopped:   stopped,
		KnownKeys: r.knownKeys(ctx, p.Name, run)}, nil
}

// knownKeys are the rule keys of project's recent findings. They are a hint, not a verdict input, so an unreadable
// store is logged and gives none (SCENARIOS LR-22).
func (r *reviews) knownKeys(ctx context.Context, project string, run model.Run) []review.RuleKey {
	if r.st == nil {
		return nil
	}
	keys, err := r.st.RuleKeys(ctx, project, r.clock.Now().Add(-review.KnownKeysWindow), review.KnownKeysMax)
	if err != nil {
		r.log.WarnContext(ctx, "review runs without the known rule keys", "project", project, "task_id", run.TaskID,
			"run_id", run.ID, "err", err)
		return nil
	}
	var out []review.RuleKey
	for _, k := range keys {
		out = append(out, review.RuleKey{Key: k.Key, Layer: k.Layer})
	}
	return out
}

// Facts recomputes the facts a review states for the current head of PR pr of p, in the project's checkout
// (SCENARIOS OC-63); it returns that head.
func (r *reviews) Facts(ctx context.Context, p config.Project, pr int) (string, []model.Fact, error) {
	p, err := r.forges.control(p)
	if err != nil {
		return "", nil, err
	}
	client, kind, err := r.forges.res.For(p.Name)
	if err != nil {
		return "", nil, fmt.Errorf("fanind: forge of project %s for the facts of PR #%d: %w", p.Name, pr, err)
	}
	f, ok := client.(review.Forge)
	if kind != forge.KindGitHub || !ok {
		return "", nil, fmt.Errorf("%w: project %s is on a %s forge; fanin computes review facts on GitHub only",
			forge.ErrInvalidRequest, p.Name, kind)
	}
	repo, err := r.forges.repo(ctx, p)
	if err != nil {
		return "", nil, fmt.Errorf("fanind: repo of project %s for the facts of PR #%d: %w", p.Name, pr, err)
	}
	cfg, err := reviewConfig(p)
	if err != nil {
		return "", nil, err
	}
	head, facts, err := review.New(r.rt, r.runner, f, r.events, cfg).Facts(ctx, review.Request{Project: p.Name,
		Repo: repo, Number: pr, Dir: p.Path})
	if err != nil {
		return "", nil, fmt.Errorf("fanind: facts of PR #%d of project %s: %w", pr, p.Name, err)
	}
	return head, facts, nil
}

// Clear releases the worktree of the review of PR pr of p a restart cut off through the reaper's removal (SCENARIOS
// RP-22).
func (r *reviews) Clear(ctx context.Context, p config.Project, pr int) error {
	p, err := r.forges.control(p)
	if err != nil {
		return err
	}
	wt := review.Worktree(p.Path, pr)
	if err := r.rm.Release(ctx, p, model.ResourceReviewWorktree, wt); err != nil {
		return fmt.Errorf("fanind: clear the review worktree of PR #%d of project %s: %w", pr, p.Name, err)
	}
	return nil
}

// Accept posts fanin/review success on head of PR pr of p for the owner's acceptance of its blockers, without a
// review run (SCENARIOS OC-50).
func (r *reviews) Accept(ctx context.Context, p config.Project, pr int, head string) error {
	client, kind, err := r.forges.res.For(p.Name)
	if err != nil {
		return fmt.Errorf("fanind: forge of project %s for the acceptance on PR #%d: %w", p.Name, pr, err)
	}
	f, ok := client.(review.Forge)
	if kind != forge.KindGitHub || !ok {
		return fmt.Errorf("%w: project %s is on a %s forge; post %s on PR #%d by hand", forge.ErrInvalidRequest,
			p.Name, kind, gate.ReviewContext, pr)
	}
	repo, err := r.forges.repo(ctx, p)
	if err != nil {
		return fmt.Errorf("fanind: repo of project %s for the acceptance on PR #%d: %w", p.Name, pr, err)
	}
	if err := review.Accept(ctx, f, repo, head); err != nil {
		return fmt.Errorf("fanind: accept PR #%d of project %s: %w", pr, p.Name, err)
	}
	return nil
}

// reviewConfig maps the project's review settings and review_checks to the review's config.
func reviewConfig(p config.Project) (review.Config, error) {
	cfg := review.Config{Skill: p.ReviewSkill, Model: p.ReviewModel, Timeout: p.ReviewTimeout.Std(),
		SkipPaths: p.ReviewSkipPaths, ScreenshotHosts: p.ReviewScreenshotHosts,
		ScreenshotCheck: p.ReviewScreenshotCheck, OwnerPathsFile: p.Gate.OwnerPathsFile}
	if p.Quality != nil {
		cfg.GuardPaths = p.Quality.GuardPaths
	}
	if p.VerifyRun != nil {
		cfg.VerifySkill = p.VerifyRun.Skill
	}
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

// storeEvents books each usage in its own transaction and removes leftover worktrees through rm.
type storeEvents struct {
	st *store.Store
	rm treeReleaser
}

// RemoveResource releases a registered leftover through the reaper's removal.
func (e storeEvents) RemoveResource(ctx context.Context, project, dir string, kind model.ResourceKind,
	locator string) error {
	return e.rm.Release(ctx, config.Project{Name: project, Path: dir}, kind, locator)
}

func (e storeEvents) RecordUsage(ctx context.Context, u model.TokenUsage) error {
	return e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.AddTokenUsage(ctx, u)
	})
}

// RecordVerifyRun stores the record of one verify run.
func (e storeEvents) RecordVerifyRun(ctx context.Context, r model.VerifyRun) error {
	return e.st.RecordVerifyRun(ctx, r)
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

// taskDecisions are the questions of the decisions the worker took that are not overturned or void, one per question
// and choice; a nil store has none (SCENARIOS OC-68).
func taskDecisions(ctx context.Context, st *store.Store, id model.TaskID) ([]string, error) {
	if st == nil {
		return nil, nil
	}
	ds, err := st.TaskDecisions(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ds))
	seen := make(map[[2]string]bool, len(ds))
	for _, d := range ds {
		key := [2]string{d.Question, d.Options[d.Chosen].Label}
		if d.DecidedBy == model.ActorFanind || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, d.Question)
	}
	return out, nil
}

// prLedger is the blocker ledger of a PR from earlier rounds; a nil store has none.
func prLedger(ctx context.Context, st *store.Store, project string, pr int) ([]model.Blocker, error) {
	if st == nil {
		return nil, nil
	}
	l, _, err := st.BlockerLedger(ctx, project, pr)
	return l, err
}

// reviewRound is the number of the next review of task id, its posted reviews that finished plus one, and those
// reviews oldest first.
func reviewRound(ctx context.Context, st *store.Store, id model.TaskID) (int, []review.PastReview, error) {
	if st == nil {
		return 0, nil, nil
	}
	evs, err := st.Events(ctx, id)
	if err != nil {
		return 0, nil, err
	}
	var history []review.PastReview
	for _, ev := range evs {
		if ev.Type == model.EventReviewResult && model.ReviewVerdict(ev.Attrs[model.AttrVerdict]) != model.ReviewFailed &&
			!strings.HasSuffix(ev.Detail, sched.HeldDetail) {
			history = append(history, review.PastReview{Head: ev.Attrs[model.AttrHead],
				Kind: model.ReviewKind(ev.Attrs[model.AttrReviewKind]), Decisions: ev.Attrs[model.AttrDecisionsKey],
				Base: ev.Attrs[model.AttrBaseBranch], MergeBase: ev.Attrs[model.AttrMergeBase],
				Earlier: ev.Attrs[model.AttrEarlierHead]})
		}
	}
	return len(history) + 1, history, nil
}
