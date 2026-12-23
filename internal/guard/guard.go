// Package guard enforces the worker rules that Claude Code's hooks can check before a command runs and when a
// session starts (docs/dev/spec/worker-contract.md, SCENARIOS GD-1 to GD-15).
package guard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/worktree"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// gitTimeout bounds each git command the guard runs in a worktree.
const gitTimeout = 30 * time.Second

// The private-data check a commit is scanned with, its exit code for a hit, and the amend a refusal points to.
const (
	privateScript = "scripts/check-private-data.sh"
	privateFound  = 1
	amendCommit   = "git commit --amend"
)

// ErrDeps is a Service built without one of its collaborators.
var ErrDeps = errors.New("guard: incomplete deps")

// Runs checks a run's token and returns the run and its task.
type Runs interface {
	Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error)
}

// Verifier runs the project's verify tier in the run's worktree (internal/verify).
type Verifier interface {
	Run(ctx context.Context, id model.RunID, token string) (faninmcp.VerifyResult, error)
}

// PRs reads a PR of a project from its forge for the stop rule (SCENARIOS GD-9).
type PRs interface {
	PRView(ctx context.Context, p config.Project, pr int) (forge.PR, error)
	// PRFiles lists the paths the PR changes.
	PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error)
}

// Deps are the Service's collaborators; all but PRs and Log are required.
type Deps struct {
	Config config.Source
	Runs   Runs
	Verify Verifier
	Runner runtime.Runner
	// Tree returns the worktree path of a run of task with hint, false when the run has none.
	Tree func(ctx context.Context, p config.Project, task model.Task, hint string) (string, bool, error)
	// PRs lets a run stop behind its base when the PR does not overlap it; nil means every behind branch refuses.
	PRs PRs
	// Log defaults to slog.Default.
	Log *slog.Logger
}

// mark is the state of a worktree whose verify tier passed.
type mark struct{ head, dirty string }

// Service answers the guard and start hook events.
type Service struct {
	d     Deps
	mu    sync.Mutex
	marks map[model.RunID]mark
}

// New returns the service; a missing collaborator is ErrDeps.
func New(d Deps) (*Service, error) {
	if d.Runs == nil || d.Verify == nil || d.Runner == nil || d.Tree == nil {
		return nil, fmt.Errorf("%w: set Runs, Verify, Runner and Tree on guard.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d, marks: map[model.RunID]mark{}}, nil
}

// Command answers a Bash command the run is about to start: a git push runs the verify tier first and is denied
// when it is not green, a git commit on the base branch, with a subject that is no Conventional Commit title or
// with private data in its added lines is denied, so is a symbolic link of a dependency dir to a path outside the
// worktree (GD-11), and so is a push of a broken test-first order (GD-13); anything else passes.
func (s *Service) Command(ctx context.Context, id model.RunID, token, command string) (faninmcp.HookAnswer, error) {
	run, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.HookAnswer{}, err
	}
	var push, commit, all bool
	var pushes []gitCall
	for _, c := range gitCalls(command) {
		switch {
		case c.sub == subPush && !c.has("--dry-run", "-n"):
			push = true
			pushes = append(pushes, c)
		case c.sub == subCommit:
			commit = true
			all = all || c.has("--all") || c.hasShort('a')
		}
	}
	links := dependencyLinks(command)
	if !push && !commit && len(links) == 0 {
		return faninmcp.HookAnswer{}, nil
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	if !ok {
		return denyAnswer(fmt.Sprintf("fanin: project %q of this run is not configured; ask the owner", task.Project)), nil
	}
	tree, ok, err := s.d.Tree(ctx, p, task, run.Hint)
	if err != nil {
		return faninmcp.HookAnswer{}, fmt.Errorf("guard: resolve the worktree of task %s: %w", task.ID, err)
	}
	if !ok {
		return faninmcp.HookAnswer{}, nil
	}
	log := s.d.Log.With("task_id", string(task.ID), "run_id", string(id), "project", p.Name)
	if ans, deny := s.checkLinks(ctx, tree, links, log); deny {
		return ans, nil
	}
	if commit {
		if ans, deny := s.checkCommit(ctx, p, tree, log); deny {
			return ans, nil
		}
		if ans, deny := s.checkSubject(ctx, command, log); deny {
			return ans, nil
		}
		if ans, deny := s.checkPrivate(ctx, tree, all, log); deny {
			return ans, nil
		}
	}
	if push {
		if ans, deny := s.checkForce(ctx, p, task, tree, pushes, log); deny {
			return ans, nil
		}
		if ans, deny := s.checkOrder(ctx, p, task, run.ID, tree, pushes, log); deny {
			return ans, nil
		}
		return s.checkPush(ctx, id, token, p, tree, log)
	}
	return faninmcp.HookAnswer{}, nil
}

// checkLinks denies a symbolic link of a dependency dir to a path outside the worktree: the install command must
// fill the directory (SCENARIOS GD-11).
func (s *Service) checkLinks(ctx context.Context, tree string, links []linkCall, log *slog.Logger) (faninmcp.HookAnswer,
	bool) {
	for _, l := range links {
		link := l.link
		if !filepath.IsAbs(link) {
			link = filepath.Join(tree, link)
		}
		if !worktree.LinkEscapes(tree, link, l.target) {
			continue
		}
		log.WarnContext(ctx, "guard: dependency link out of the worktree denied", "link", link, "target", l.target)
		return denyAnswer(fmt.Sprintf("fanin: a link of %s to %s leads outside your worktree and is denied; run the "+
			"project's install command (e.g. npm ci) in the worktree instead, so the directory holds its own "+
			"dependencies", filepath.Base(link), l.target)), true
	}
	return faninmcp.HookAnswer{}, false
}

// checkCommit denies a commit while the worktree is on the base branch; a branch it cannot read is a denial too.
func (s *Service) checkCommit(ctx context.Context, p config.Project, tree string, log *slog.Logger) (faninmcp.HookAnswer,
	bool) {
	out, err := s.git(ctx, tree, "branch", "--show-current")
	if err != nil {
		log.WarnContext(ctx, "guard: cannot read the branch", "err", err)
		return denyAnswer(fmt.Sprintf("fanin: cannot read the current branch (%v); fix the worktree and commit again", err)), true
	}
	if branch := strings.TrimSpace(out); branch == p.Base {
		log.WarnContext(ctx, "guard: commit on the base branch denied", "branch", branch)
		return denyAnswer(fmt.Sprintf("fanin: never commit on %s; create a branch (git switch -c <type>/<slug>) "+
			"and commit there", p.Base)), true
	}
	return faninmcp.HookAnswer{}, false
}

// checkSubject denies a commit whose -m subject is not a Conventional Commit title: the title would fail PR
// hygiene, and only an amend of the unpushed commit fixes it without a history rewrite.
func (s *Service) checkSubject(ctx context.Context, command string, log *slog.Logger) (faninmcp.HookAnswer, bool) {
	subject, ok := commitSubject(command)
	if !ok || forge.ConventionalTitle(subject) {
		return faninmcp.HookAnswer{}, false
	}
	log.WarnContext(ctx, "guard: commit with a non-conventional subject denied", "subject", subject)
	return denyAnswer(fmt.Sprintf("fanin: the commit subject %q is not a Conventional Commit title "+
		"(<type>[(scope)][!]: <subject>, type one of %s); commit again with a title in that form in the first "+
		"line of the message, or fix an unpushed commit with %s before you push", subject,
		strings.Join(forge.CommitTypes, "|"), amendCommit)), true
}

// checkPrivate denies a commit whose added lines match the project's private-data check (scripts/check-private-data.sh
// --staged); a project without that script is not scanned, and a scan that cannot run is a denial.
func (s *Service) checkPrivate(ctx context.Context, tree string, all bool, log *slog.Logger) (faninmcp.HookAnswer,
	bool) {
	var exit *runtime.ExitError
	if _, err := s.git(ctx, tree, "cat-file", "-e", "HEAD:"+privateScript); errors.As(err, &exit) {
		return faninmcp.HookAnswer{}, false
	} else if err != nil {
		log.WarnContext(ctx, "guard: cannot look up the private-data check", "err", err)
		return denyAnswer(fmt.Sprintf("fanin: cannot look up %s (%v); fix the worktree and commit again", privateScript,
			err)), true
	}
	args := []string{privateScript, "--staged"}
	if all {
		args = append(args, "--all")
	}
	_, err := s.d.Runner.Run(ctx, runtime.Cmd{Argv: append([]string{"bash"}, args...), Dir: tree, Timeout: gitTimeout})
	if err == nil {
		return faninmcp.HookAnswer{}, false
	}
	if errors.As(err, &exit) && exit.Code == privateFound {
		log.WarnContext(ctx, "guard: commit with private data denied")
		return denyAnswer(fmt.Sprintf("fanin: the lines this commit adds hold private data:\n%s\nRemove it, stage the "+
			"fix and commit again; fix an unpushed commit with %s before you push, never in a later commit (history "+
			"checks scan every commit)", exit.StderrTail, amendCommit)), true
	}
	log.WarnContext(ctx, "guard: private-data check could not run", "err", err)
	return denyAnswer(fmt.Sprintf("fanin: the private-data check could not run (%v); fix that and commit again",
		err)), true
}

// checkForce lets a force push through only as a lease of the task's own branch: a plain force, the base branch and
// any other branch are denied, and so is a branch it cannot read. A denial ends with the ready-to-run lease command.
func (s *Service) checkForce(ctx context.Context, p config.Project, task model.Task, tree string, pushes []gitCall,
	log *slog.Logger) (faninmcp.HookAnswer, bool) {
	var leases []gitCall
	plain := false
	for _, c := range pushes {
		switch c.pushForce() {
		case plainForce:
			plain = true
		case leaseForce:
			leases = append(leases, c)
		}
	}
	if !plain && len(leases) == 0 {
		return faninmcp.HookAnswer{}, false
	}
	own, err := s.ownBranch(ctx, task, tree)
	if err != nil {
		log.WarnContext(ctx, "guard: cannot read the branch", "err", err)
		return denyAnswer(fmt.Sprintf("fanin: cannot read the current branch (%v); fix the worktree and push again",
			err)), true
	}
	lease := leaseCommand(own)
	if plain {
		log.WarnContext(ctx, "guard: plain force push denied")
		return denyAnswer("fanin: a plain force push is denied; rewrite your own branch with:\n" + lease), true
	}
	for _, c := range leases {
		targets := c.pushTargets(own)
		if len(targets) == 0 || c.has(flagAll, flagMirror, flagTags, flagPrune) {
			log.WarnContext(ctx, "guard: force push without an explicit own-branch refspec denied")
			return denyAnswer("fanin: a force push needs an explicit refspec of your own branch and no --all, " +
				"--mirror, --tags or --prune; run:\n" + lease), true
		}
		for _, dst := range targets {
			switch {
			case dst == p.Base:
				log.WarnContext(ctx, "guard: force push to the base branch denied", "branch", dst)
				return denyAnswer(fmt.Sprintf("fanin: a force push to the base branch %s (base branch) is denied", p.Base)), true
			case dst != own:
				log.WarnContext(ctx, "guard: force push to a foreign branch denied", "branch", dst)
				return denyAnswer(fmt.Sprintf("fanin: a force push to %s (foreign branch) is denied; "+
					"only your own branch %s may be rewritten", dst, own)), true
			}
		}
	}
	return faninmcp.HookAnswer{}, false
}

// leaseCommand is the force push the guard lets through for the branch own.
func leaseCommand(own string) string {
	return fmt.Sprintf("git push %s origin %s", flagLease, own)
}

// ownBranch is the task's branch, the current branch of the worktree before the task has one.
func (s *Service) ownBranch(ctx context.Context, task model.Task, tree string) (string, error) {
	if task.Branch != "" {
		return task.Branch, nil
	}
	out, err := s.git(ctx, tree, "branch", "--show-current")
	return strings.TrimSpace(out), err
}

// checkOrder denies a push of the task branch whose test-first order the review would report as broken, and one whose
// order cannot be computed (SCENARIOS GD-13 to GD-15).
func (s *Service) checkOrder(ctx context.Context, p config.Project, task model.Task, run model.RunID, tree string,
	pushes []gitCall, log *slog.Logger) (faninmcp.HookAnswer, bool) {
	refuse := func(err error) (faninmcp.HookAnswer, bool) {
		log.WarnContext(ctx, "guard: cannot check the test-first order, push denied", "err", err)
		return denyAnswer(fmt.Sprintf("fanin: push denied, cannot check the test-first order (%v); fix that and push again",
			err)), true
	}
	if ok, err := s.reportsOrder(p); err != nil {
		return refuse(err)
	} else if !ok {
		return faninmcp.HookAnswer{}, false
	}
	own, err := s.ownBranch(ctx, task, tree)
	if err != nil {
		return refuse(err)
	}
	for _, c := range pushes {
		src := c.pushSource(own)
		if src == "" {
			continue
		}
		head, err := s.git(ctx, tree, "rev-parse", "--verify", "--end-of-options", src+"^{commit}")
		if err != nil {
			return refuse(err)
		}
		broken, err := review.PushOrder(ctx, s.d.Runner, review.Request{Project: p.Name, TaskID: task.ID, RunID: run,
			Dir: tree, Head: strings.TrimSpace(head)}, p.Base, p.ReviewSkipPaths)
		if err != nil {
			return refuse(err)
		}
		if broken != nil {
			log.WarnContext(ctx, "guard: push denied, test-first order broken", "commit", broken.Commit)
			return denyAnswer(fmt.Sprintf("fanin: push denied, the test-first order is broken: commit %s changes source "+
				"before any test-only commit; its files: %s\nFix: put the failing tests in a commit of their own before it; "+
				"a rewrite of your own task branch is pushed with --force-with-lease, as a command of its own after the "+
				"rewrite:\n%s", broken.Commit, broken.FileList(), leaseCommand(own))), true
		}
	}
	return faninmcp.HookAnswer{}, false
}

// reportsOrder reports whether fanind's review states the test-first order for p: it reviews GitHub projects only.
func (s *Service) reportsOrder(p config.Project) (bool, error) {
	if p.Forge == "" {
		return false, nil
	}
	f, ok := s.d.Config.Current().Forges[p.Forge]
	if !ok {
		return false, fmt.Errorf("guard: forge %q of project %s is not configured; add it to forges.yaml", p.Forge, p.Name)
	}
	return f.Kind == config.ForgeGitHub, nil
}

// pushSource is the revision a push call sends to the branch own, HEAD when it names no refspec or one the shell
// expands; "" when it sends none to own.
func (c gitCall) pushSource(own string) string {
	if c.has("--delete", "-d") {
		return ""
	}
	if i := slices.IndexFunc(c.args, func(a string) bool { return strings.ContainsAny(a, "<>") }); i >= 0 {
		c.args = c.args[:i] // a redirect is no refspec
	}
	var specs []string
	for _, a := range c.args {
		if !strings.HasPrefix(a, "-") {
			specs = append(specs, strings.TrimPrefix(a, "+"))
		}
	}
	if len(specs) < 2 {
		return refHead
	}
	for i, dst := range c.pushTargets(own) {
		src, _, _ := strings.Cut(specs[i+1], ":")
		switch {
		case strings.ContainsAny(specs[i+1], "$`"):
			return refHead
		case strings.TrimPrefix(dst, "+") == own:
			return src
		}
	}
	return ""
}

// checkPush runs the verify tier unless this very head and tree already passed it.
func (s *Service) checkPush(ctx context.Context, id model.RunID, token string, p config.Project, tree string,
	log *slog.Logger) (faninmcp.HookAnswer, error) {
	now, err := s.state(ctx, tree)
	if err != nil {
		log.WarnContext(ctx, "guard: cannot read the head", "err", err)
		return denyAnswer(fmt.Sprintf("fanin: cannot read the head of the worktree (%v); fix it and push again", err)), nil
	}
	if err := mergecheck.Check(ctx, s.d.Runner, tree, mergecheck.All); err != nil {
		log.WarnContext(ctx, "guard: push denied, bad merge", "err", err)
		return denyAnswer("fanin: push denied, " + err.Error() + "\nFix it, commit and push again."), nil
	}
	s.mu.Lock()
	done := s.marks[id] == now
	s.mu.Unlock()
	if done {
		return faninmcp.HookAnswer{}, nil
	}
	res, err := s.d.Verify.Run(ctx, id, token)
	switch {
	case errors.Is(err, verify.ErrNotConfigured), errors.Is(err, verify.ErrNoWorktree):
		return faninmcp.HookAnswer{}, nil
	case err != nil:
		log.WarnContext(ctx, "guard: verify could not run, push denied", "err", err)
		return denyAnswer(fmt.Sprintf("fanin: the verify tier could not run (%v); fix that, then push again", err)), nil
	case res.Outcome != faninmcp.OutcomePass:
		log.WarnContext(ctx, "guard: push denied, verify not green", "outcome", string(res.Outcome), "step", res.Step)
		return denyAnswer("fanin: push denied, " + res.Text() + "\nFix it and push again."), nil
	}
	if after, err := s.state(ctx, tree); err == nil && after == now {
		s.mu.Lock()
		s.marks[id] = now
		s.mu.Unlock()
	}
	return faninmcp.HookAnswer{}, nil
}

// state is the head commit and the uncommitted changes of the worktree.
func (s *Service) state(ctx context.Context, tree string) (mark, error) {
	head, err := s.git(ctx, tree, "rev-parse", "HEAD")
	if err != nil {
		return mark{}, err
	}
	dirty, err := s.git(ctx, tree, "status", "--porcelain")
	if err != nil {
		return mark{}, err
	}
	return mark{head: strings.TrimSpace(head), dirty: dirty}, nil
}

// Start answers the start of a session with the run's branch, base and open PR.
func (s *Service) Start(ctx context.Context, id model.RunID, token string) (faninmcp.HookAnswer, error) {
	_, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.HookAnswer{}, err
	}
	p, _ := s.d.Config.Current().Project(task.Project)
	var b strings.Builder
	fmt.Fprintf(&b, "fanin task %s of project %s; base branch %s", task.ID, task.Project, p.Base)
	if task.Branch != "" {
		fmt.Fprintf(&b, "; branch %s", task.Branch)
	}
	if task.PR > 0 {
		fmt.Fprintf(&b, "; open PR #%d", task.PR)
	}
	b.WriteString(". Hooks check pushes, commits and stops.")
	return faninmcp.HookAnswer{Context: b.String()}, nil
}

func (s *Service) git(ctx context.Context, dir string, args ...string) (string, error) {
	res, err := s.d.Runner.Run(ctx, runtime.Cmd{Argv: append([]string{gitBin}, args...), Dir: dir, Timeout: gitTimeout})
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(res.Stdout), nil
}

func denyAnswer(reason string) faninmcp.HookAnswer {
	return faninmcp.HookAnswer{Deny: true, Reason: reason}
}
