package main

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"path"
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
	"github.com/polandy/fanin/internal/scope"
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
	tokens map[string]forge.Secret
	// readFile reads a token_file.
	readFile func(string) ([]byte, error)
	// pending are the token_file values Check read, applied by Apply.
	pending map[string]string
	// mirrors runs the CI mirror of Gitea projects on PR heads (SCENARIOS GT-11).
	mirrors *mirrorRuns
}

var (
	_ sched.PRGates      = (*forges)(nil)
	_ sched.BaseCI       = (*forges)(nil)
	_ sched.CIFixes      = (*forges)(nil)
	_ sched.FailLogs     = (*forges)(nil)
	_ sched.Merger       = (*forges)(nil)
	_ sched.ReviewTexts  = (*forges)(nil)
	_ sched.ForgeOutages = (*forges)(nil)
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

// Check refuses a config whose loop: fanin project names a forge without a client (clients are built at start,
// CR-8). It already lets the resolver serve the added projects next to the old ones, so the scheduler never asks
// for a project the resolver does not know; Apply drops the removed ones.
func (f *forges) Check(next config.Config) error {
	pending, err := f.readTokenFiles(next)
	if err != nil {
		return err
	}
	f.pending = pending
	union := maps.Clone(f.projects)
	maps.Copy(union, faninForges(next))
	return f.res.SetProjects(union)
}

// readTokenFiles re-reads the token_file of every forge with a client; one that cannot be read refuses the reload
// and the running tokens stay (SCENARIOS CR-13, CR-14).
func (f *forges) readTokenFiles(next config.Config) (map[string]string, error) {
	out := map[string]string{}
	for name := range f.tokens {
		fg := next.Forges[name]
		if fg.TokenFile == "" {
			continue
		}
		token, err := fg.Token(nil, f.readFile)
		if err != nil {
			return nil, fmt.Errorf("forge %q: %w", name, err)
		}
		out[name] = token
	}
	return out, nil
}

// Apply narrows the resolver to the projects of next; Check made every forge of it known.
func (f *forges) Apply(next config.Config) {
	for name, token := range f.pending {
		f.tokens[name].Replace(token)
	}
	f.pending = nil
	f.projects = faninForges(next)
	if err := f.res.SetProjects(f.projects); err != nil {
		f.log.Error("forges: project set after the reload", "err", err)
	}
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

// workflowDirs hold the CI job definitions; a diff in one touches every failing job (SCENARIOS MG-8).
var workflowDirs = []string{".github/workflows/", ".gitea/workflows/"}

// FixesRed reports whether open PR pr of p is green on every check and its diff touches a failing job of red: a
// workflow file, or a file whose name is part of a failing check's name (SCENARIOS MG-8).
func (f *forges) FixesRed(ctx context.Context, p config.Project, pr int, red []string) (bool, error) {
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
	if view.State != forge.StateOpen || len(view.Checks) == 0 {
		return false, nil
	}
	for _, c := range view.Checks {
		if c.State != forge.CheckSuccess && c.State != forge.CheckSkipped {
			return false, nil
		}
	}
	files, err := client.Files(ctx, repo, pr)
	if err != nil {
		return false, err
	}
	for _, name := range files {
		if touchesJob(name, red) {
			return true, nil
		}
	}
	return false, nil
}

// touchesJob reports whether the changed file touches one of the failing checks.
func touchesJob(file string, red []string) bool {
	for _, d := range workflowDirs {
		if strings.HasPrefix(file, d) {
			return true
		}
	}
	base := strings.TrimSuffix(path.Base(file), path.Ext(file))
	for _, r := range red {
		if base != "" && strings.Contains(strings.ToLower(r), strings.ToLower(base)) {
			return true
		}
	}
	return false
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
	return client.SquashMerge(ctx, req)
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

// repo reads owner/name from the origin remote of p's checkout.
func (f *forges) repo(ctx context.Context, p config.Project) (string, error) {
	res, err := f.runner.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", p.Path, "remote", "get-url", "origin"},
		Timeout: runtime.GitTimeout})
	if err != nil {
		return "", fmt.Errorf("read the origin of %s at %s: %w; set origin to the forge URL of the repo", p.Name,
			p.Path, err)
	}
	repo, err := doctor.ParseRepo(strings.TrimSpace(string(res.Stdout)))
	if err != nil {
		return "", fmt.Errorf("origin of %s at %s: %w", p.Name, p.Path, err)
	}
	return repo, nil
}

// PostScope posts fanin/scope on head of PR pr of p from the task's allowed paths (SCENARIOS SC-2).
func (f *forges) PostScope(ctx context.Context, p config.Project, pr int, head string, allowed []string) (
	forge.StatusState, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return "", err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return "", err
	}
	return scope.Post(ctx, client, repo, pr, head, allowed)
}
