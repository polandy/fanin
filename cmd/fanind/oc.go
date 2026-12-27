package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// ocDelivery is the scheduler's opencode delivery seam: sched.OCPush on the project's forge (SCENARIOS OC-1, OC-12).
type ocDelivery struct {
	forges *forges
	cfg    map[string]config.Forge
	runner runtime.Runner
}

var _ sched.OCDelivery = ocDelivery{}

// Deliver pushes branch of p from the sandbox remote and returns its open PR.
func (d ocDelivery) Deliver(ctx context.Context, p config.Project, branch string) (sched.OCPR, error) {
	client, kind, err := d.forges.res.For(p.Name)
	if err != nil {
		return sched.OCPR{}, fmt.Errorf("fanind: forge of project %s for the delivery of %s: %w", p.Name, branch, err)
	}
	f, ok := client.(sched.OCForge)
	if !ok {
		return sched.OCPR{}, fmt.Errorf("%w: project %s is on a %s forge that cannot open PRs; push %s by hand",
			sched.ErrOCForge, p.Name, kind, branch)
	}
	return sched.OCPush{Runner: d.runner, Forge: f, Forges: d.cfg, Repo: d.forges.repo}.Deliver(ctx, p, branch)
}

// ocReviews is the scheduler's sandbox review seam: review.Opencode with the project's review_model and
// review_timeout, in the sandbox clone named after the project (SCENARIOS OC-4, OC-12).
type ocReviews struct {
	st     *store.Store
	forges *forges
	runner runtime.Runner
}

var _ sched.OCReviewer = ocReviews{}

// Review reviews pr in the sandbox and posts its comment and fanin/review.
func (o ocReviews) Review(ctx context.Context, p config.Project, pr sched.OCPR) error {
	client, kind, err := o.forges.res.For(p.Name)
	if err != nil {
		return fmt.Errorf("fanind: forge of project %s for the review of PR #%d: %w", p.Name, pr.Number, err)
	}
	f, ok := client.(review.CommentForge)
	if kind != forge.KindGitHub || !ok {
		return fmt.Errorf("%w: project %s is on a %s forge; fanin reviews GitHub projects only, review its PR #%d "+
			"by hand", forge.ErrInvalidRequest, p.Name, kind, pr.Number)
	}
	var head string
	if p.ScopeMode == config.ScopeAdvise {
		cur, err := f.PR(ctx, pr.Repo, pr.Number)
		if err != nil {
			return fmt.Errorf("fanind: head of PR #%d of project %s for its files outside the scope: %w", pr.Number, p.Name, err)
		}
		head = cur.HeadSHA
	}
	area, err := o.forges.outsideScope(ctx, o.st, p, pr.TaskID, client, pr.Repo, pr.Number, head)
	if err != nil {
		return err
	}
	cfg := review.DefaultOpencodeConfig()
	cfg.Model, cfg.Timeout, cfg.Texts = p.ReviewModel, p.ReviewTimeout.Std(), o.forges.texts
	_, err = review.NewOpencode(o.runner, f, cfg).Review(ctx, review.OpencodeRequest{Project: p.Name, Label: p.Name,
		Repo: pr.Repo, Number: pr.Number, Dir: p.Path, Scope: area})
	if err != nil {
		return fmt.Errorf("fanind: opencode review of PR #%d of project %s: %w", pr.Number, p.Name, err)
	}
	return nil
}
