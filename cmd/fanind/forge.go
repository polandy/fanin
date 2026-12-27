package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/cleanup"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/gitea"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/verify"
)

// GiteaTimeout bounds one call to a Gitea or Forgejo API.
const GiteaTimeout = 30 * time.Second

// forges is the scheduler's forge seam: the gate of each PR and the checks of each base branch of the projects
// with loop: fanin. The repo is read from the origin of the project's checkout on every call.
type forges struct {
	res    *forge.Resolver
	runner runtime.Runner
	clock  clock.Clock
	log    *slog.Logger
	// projects is the forge name of each loop: fanin project the resolver serves; a reload replaces it.
	projects map[string]string
	required requiredCache
	// tokens is the token of each forge with a client; Apply replaces the ones read from a token_file (CR-13).
	tokens   map[string]forge.Secret
	readFile func(string) ([]byte, error) // reads a token_file
	// pending are the token_file values Check read, applied by Apply.
	pending map[string]string
	// mirrors runs the CI mirror of Gitea projects on PR heads (SCENARIOS GT-11).
	mirrors *mirrorRuns
	// book holds the verify outcomes posted on PR heads; nil posts none (SCENARIOS GT-14).
	book         *verify.Book
	reservations prReservations              // the numbers a PR's task reserved; nil checks none (CH-53)
	learns       prLearnCause                // the cause of a PR's learn task; nil checks none (LR-8)
	live         config.Source               // names each project's first host; nil takes the given project's (LD-14)
	mirrorDir    func(config.Project) string // control-side mirror of a remote project; nil refuses them (RH-8)
	trees        runtime.Runner              // runs git in the runs' worktrees where they are; nil is runner
	feed         sched.BaseFeed              // feeds a remote project's clone; nil fails its pushes (RH-39)
	origins      seenRepos                   // the repos each project's origin named since the start (MG-43)
}

var (
	_ sched.PRGates      = (*forges)(nil)
	_ sched.BaseCI       = (*forges)(nil)
	_ sched.CIFixes      = (*forges)(nil)
	_ sched.FailLogs     = (*forges)(nil)
	_ sched.Merger       = (*forges)(nil)
	_ sched.ReviewTexts  = (*forges)(nil)
	_ sched.ForgeOutages = (*forges)(nil)
	_ sched.PushPRs      = (*forges)(nil)
	_ cleanup.Forge      = (*forges)(nil)
)

// newForges builds a client for each forge a loop: fanin project names; a Gitea forge without its token is an
// error wrapping forge.ErrNoSecret, a GitHub forge without one leaves gh on its own login.
func newForges(cfg config.Config, runner runtime.Runner, getenv func(string) string, readFile func(string) ([]byte, error), clk clock.Clock,
	log *slog.Logger, opts ...github.Option) (*forges, error) {
	named := map[string]forge.Named{}
	scrub, err := newScrubber(cfg.Redaction)
	if err != nil {
		return nil, err
	}
	projects := map[string]string{}
	tokens := map[string]forge.Secret{}
	lookup := func(k string) (string, bool) { v := getenv(k); return v, v != "" }
	for _, p := range cfg.Projects {
		if p.Loop != config.LoopFanin {
			continue
		}
		projects[p.Name] = p.Forge
		if _, ok := named[p.Forge]; ok {
			continue
		}
		f, ok := cfg.Forges[p.Forge]
		if !ok {
			continue
		}
		value, err := f.Token(getenv, readFile)
		if err != nil {
			return nil, fmt.Errorf("forge %q of project %s: %w", p.Forge, p.Name, err)
		}
		token := forge.NewSecret(value)
		tokens[p.Forge] = token
		switch forge.Kind(f.Kind) {
		case forge.KindGitHub:
			named[p.Forge] = forge.Named{Kind: forge.KindGitHub, Client: github.New(runner, clk, log, append([]github.Option{
				github.WithScrubber(scrub), github.WithToken(token),
			}, opts...)...)}
		case forge.KindGitea:
			if f.TokenFile == "" {
				if _, err := forge.SecretFromEnv(f.TokenEnv, lookup); err != nil {
					return nil, fmt.Errorf("forge %q of project %s: %w", p.Forge, p.Name, err)
				}
			}
			c, err := gitea.New(&http.Client{Timeout: GiteaTimeout}, f.URL, token, log, gitea.WithScrubber(scrub))
			if err != nil {
				return nil, fmt.Errorf("forge %q of project %s: %w", p.Forge, p.Name, err)
			}
			named[p.Forge] = forge.Named{Kind: forge.KindGitea, Client: c}
		}
	}
	res, err := forge.NewResolver(named, projects)
	if err != nil {
		return nil, fmt.Errorf("fix forges.yaml: %w", err)
	}
	return &forges{res: res, runner: runner, clock: clk, log: log, projects: projects, tokens: tokens, readFile: readFile,
		mirrors: newMirrorRuns(runner, log)}, nil
}

// newForgeLimiter is the process-wide limiter of forge_calls (SCENARIOS GH-98).
func newForgeLimiter(cfg config.Config, clk clock.Clock) *forge.Limiter {
	return forge.NewLimiter(clk, cfg.ForgeCalls.MaxConcurrent, cfg.ForgeCalls.MinSpacing.Std())
}

// faninForges is the forge name of each loop: fanin project of cfg.
func faninForges(cfg config.Config) map[string]string {
	out := map[string]string{}
	for _, p := range cfg.Projects {
		if p.Loop == config.LoopFanin {
			out[p.Name] = p.Forge
		}
	}
	return out
}

// newScrubber builds the filter of every forge post from the redaction config.
func newScrubber(r config.Redaction) (*forge.Scrubber, error) {
	cfg := forge.ScrubConfig{Hosts: r.Hosts}
	for _, p := range r.Patterns {
		cfg.Patterns = append(cfg.Patterns, forge.Pattern{Match: p.Match, Replace: p.Replace})
	}
	s, err := forge.NewScrubber(cfg)
	if err != nil {
		return nil, fmt.Errorf("fix redaction in fanin.yaml: %w", err)
	}
	return s, nil
}

// BaseChecks reads the head of p's base branch and its checks (SCENARIOS MG-8).
func (f *forges) BaseChecks(ctx context.Context, p config.Project) (forge.BranchHead, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return forge.BranchHead{}, err
	}
	bc, ok := client.(forge.BranchChecks)
	if !ok {
		return forge.BranchHead{}, fmt.Errorf("%w: forge %q of %s cannot read branch checks", forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return forge.BranchHead{}, err
	}
	return bc.BranchChecks(ctx, repo, p.Base)
}

// Merged reports whether PR pr of p is merged (SCENARIOS MG-8).
func (f *forges) Merged(ctx context.Context, p config.Project, pr int) (bool, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return false, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return false, err
	}
	view, err := client.PR(ctx, repo, pr)
	if err != nil {
		return false, err
	}
	return view.State == forge.StateMerged, nil
}

// PRView reads PR pr of p with its checks for a handover (SCENARIOS AW-35).
func (f *forges) PRView(ctx context.Context, p config.Project, pr int) (forge.PR, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return forge.PR{}, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return forge.PR{}, err
	}
	return client.PR(ctx, repo, pr)
}

// PRFiles lists the paths PR pr of p changes (SCENARIOS GD-9).
func (f *forges) PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	return client.Files(ctx, repo, pr)
}

// FailedLog reads the tail of the failed CI step's log on the head of PR pr of p (SCENARIOS GH-9).
func (f *forges) FailedLog(ctx context.Context, p config.Project, pr int) (string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return "", err
	}
	fl, ok := client.(forge.FailLogs)
	if !ok {
		return "", fmt.Errorf("%w: forge %q of %s cannot read CI logs", forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return "", err
	}
	head, err := client.PR(ctx, repo, pr)
	if err != nil {
		return "", err
	}
	return fl.FailedLog(ctx, repo, head.HeadSHA, forge.FailLogMax)
}

// ReviewText reads the latest review comment of PR pr of p, whole, Blockers first (SCENARIOS GH-10).
func (f *forges) ReviewText(ctx context.Context, p config.Project, pr int) (string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return "", err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return "", err
	}
	rf, ok := client.(review.Forge)
	if !ok {
		return "", fmt.Errorf("%w: forge %q of %s cannot read PR comments", forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	comments, err := rf.Comments(ctx, repo, pr)
	if err != nil {
		return "", err
	}
	return review.LatestText(comments)
}

// Merge squash-merges PR pr of p bound to head with p's merge trailers (SCENARIOS MG-6); an empty head is
// forge.ErrNoHead before any forge call (SCENARIOS MG-20).
func (f *forges) Merge(ctx context.Context, p config.Project, pr int, head string) error {
	if head == "" {
		return fmt.Errorf("%w: %s PR #%d; gate the PR so its merge binds to the head the gate passed", forge.ErrNoHead,
			p.Name, pr)
	}
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return err
	}
	view, err := client.PR(ctx, repo, pr)
	if err != nil {
		return fmt.Errorf("read %s#%d before its merge: %w", repo, pr, err)
	}
	if view.State == forge.StateMerged {
		return nil
	}
	if view.HeadSHA != head {
		return fmt.Errorf("%w: %s#%d: head is %s, the gate passed %s; gate the new head first", forge.ErrHeadMoved, repo, pr, view.HeadSHA, head)
	}
	var trailers []forge.Trailer
	for i, line := range p.Merge.Trailers {
		t, err := forge.ParseTrailer(line)
		if err != nil {
			return fmt.Errorf("merge.trailers[%d] of %s: %w", i, p.Name, err)
		}
		trailers = append(trailers, t)
	}
	messages, err := client.Commits(ctx, repo, pr)
	if err != nil {
		return fmt.Errorf("read the commits of %s#%d before its merge: %w", repo, pr, err)
	}
	req, err := forge.NewSquash(view, append(trailers, forge.CommitTrailers(messages)...))
	if err != nil {
		return err
	}
	return mergeGuarded(ctx, client, f.book, p.Name, view, req)
}

// HeadBranch reads the head branch of PR pr of p; a merged PR keeps it.
func (f *forges) HeadBranch(ctx context.Context, p config.Project, pr int) (string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return "", err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return "", err
	}
	view, err := client.PR(ctx, repo, pr)
	if err != nil {
		return "", fmt.Errorf("read %s#%d for its head branch: %w", repo, pr, err)
	}
	return view.HeadBranch, nil
}

// DeleteBranch deletes branch on p's forge; one already gone is forge.ErrNotFound.
func (f *forges) DeleteBranch(ctx context.Context, p config.Project, branch string) error {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return err
	}
	return client.DeleteBranch(ctx, repo, branch)
}

// pushedRefs returns the client and repo of p, or forge.ErrNoPushedRefs for a forge without CI on fanind's refs.
func (f *forges) pushedRefs(ctx context.Context, p config.Project) (forge.PushedRefs, forge.Forge, string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, nil, "", err
	}
	refs, ok := client.(forge.PushedRefs)
	if !ok {
		return nil, nil, "", fmt.Errorf("%w: forge %q of project %s; leave gate.full_checks unset", forge.ErrNoPushedRefs,
			p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	return refs, client, repo, err
}

// PushPR reads PR pr of p for a push to remote, which must be p's repo; a worker can rewrite the checkout's origin, so
// an origin that ever named another repo gives no PR (SCENARIOS MG-51).
func (f *forges) PushPR(ctx context.Context, p config.Project, remote string, pr int) (forge.PR, error) {
	_, client, repo, err := f.pushedRefs(ctx, p)
	if err != nil {
		return forge.PR{}, err
	}
	if err := f.origins.steady(p.Name); err != nil {
		return forge.PR{}, err
	}
	target, err := doctor.ParseRepo(strings.TrimSpace(remote))
	if err != nil {
		return forge.PR{}, fmt.Errorf("push for %s: %w", p.Name, err)
	}
	if target != repo {
		return forge.PR{}, fmt.Errorf("%w: push for %s to %s, its repo is %s; check origin", forge.ErrInvalidRequest, p.Name,
			target, repo)
	}
	return client.PR(ctx, repo, pr)
}

// RefChecks reads every check of commit sha of p with the ref its run was for (SCENARIOS MG-53).
func (f *forges) RefChecks(ctx context.Context, p config.Project, sha string) ([]forge.RefCheck, error) {
	refs, _, repo, err := f.pushedRefs(ctx, p)
	if err != nil {
		return nil, err
	}
	return refs.RefChecks(ctx, repo, sha)
}

// CommitTree reads the tree of commit sha of p from the forge (SCENARIOS MG-53).
func (f *forges) CommitTree(ctx context.Context, p config.Project, sha string) (string, error) {
	refs, _, repo, err := f.pushedRefs(ctx, p)
	if err != nil {
		return "", err
	}
	return refs.CommitTree(ctx, repo, sha)
}
