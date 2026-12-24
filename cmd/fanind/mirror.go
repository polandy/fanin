package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/runtime"
)

// The git words of a mirror run: the remote, the PR head ref of Gitea and Forgejo and the worktree name suffix.
const (
	gitProgram     = "git"
	gitFetch       = "fetch"
	gitWorktree    = "worktree"
	mirrorRemote   = "origin"
	mirrorPullRef  = "refs/pull/%d/head"
	mirrorTreeName = "-mirror-"
	mirrorLogMax   = 4096
)

// mirrorRuns runs the CI mirror of Gitea projects on PR heads and remembers the outcome per head, so the gate's
// polls run it once (SCENARIOS GT-11).
type mirrorRuns struct {
	runner runtime.Runner
	log    *slog.Logger
	mu     sync.Mutex
	done   map[mirrorKey]gate.MirrorResult
	locks  map[string]*sync.Mutex
}

type mirrorKey struct {
	repo   string
	number int
	head   string
}

func newMirrorRuns(r runtime.Runner, log *slog.Logger) *mirrorRuns {
	return &mirrorRuns{runner: r, log: log, done: map[mirrorKey]gate.MirrorResult{}, locks: map[string]*sync.Mutex{}}
}

// For returns the gate's mirror of p, nil for a project without quality.mirror.
func (m *mirrorRuns) For(p config.Project) gate.Mirror {
	if p.Quality == nil || p.Quality.Mirror == "" {
		return nil
	}
	// The mirror runs here, whatever host the task of the PR is on.
	return mirrorRun{runs: m, p: p.OnHost(config.HostLocal)}
}

type mirrorRun struct {
	runs *mirrorRuns
	p    config.Project
}

// Run fetches PR number's head, checks it out detached next to p's checkout, runs quality.mirror there and removes
// the worktree. A red mirror is a failed result; a fetch, checkout or timeout is an error (SCENARIOS GT-12).
func (r mirrorRun) Run(ctx context.Context, repo string, number int, head string) (gate.MirrorResult, error) {
	m := r.runs
	lock := m.lock(r.p.Path)
	lock.Lock()
	defer lock.Unlock()
	key := mirrorKey{repo, number, head}
	m.mu.Lock()
	res, ok := m.done[key]
	m.mu.Unlock()
	if ok {
		return res, nil
	}
	res, err := r.execute(ctx, number, head)
	if err != nil {
		return gate.MirrorResult{}, err
	}
	m.mu.Lock()
	for k := range m.done {
		if k.repo == repo && k.number == number {
			delete(m.done, k)
		}
	}
	m.done[key] = res
	m.mu.Unlock()
	return res, nil
}

func (r mirrorRun) execute(ctx context.Context, number int, head string) (gate.MirrorResult, error) {
	dir := filepath.Join(filepath.Dir(r.p.Path), filepath.Base(r.p.Path)+mirrorTreeName+strconv.Itoa(number))
	if r.p.WorktreeDir != "" {
		dir = filepath.Join(r.p.WorktreeDir, filepath.Base(r.p.Path)+mirrorTreeName+strconv.Itoa(number))
	}
	ref := fmt.Sprintf(mirrorPullRef, number)
	if err := r.git(ctx, gitFetch, "--quiet", mirrorRemote, ref); err != nil {
		return gate.MirrorResult{}, err
	}
	if err := r.git(ctx, gitWorktree, "add", "--detach", "--force", dir, head); err != nil {
		return gate.MirrorResult{}, err
	}
	defer func() {
		if err := r.git(context.WithoutCancel(ctx), gitWorktree, "remove", "--force", dir); err != nil {
			r.runs.log.WarnContext(ctx, "mirror: remove the worktree by hand", "project", r.p.Name, "dir", dir, "err", err)
		}
	}()
	out, err := r.runs.runner.Run(ctx, runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, r.p.Quality.Mirror}, Dir: dir,
		Env: []string{hook.EnvProject + "=" + r.p.Name}, Timeout: r.p.PushVerifyTimeout.Std()})
	var exit *runtime.ExitError
	switch {
	case err == nil:
		return gate.MirrorResult{Passed: true}, nil
	case errors.As(err, &exit):
		return gate.MirrorResult{Log: mirrorLog(out, exit)}, nil
	}
	return gate.MirrorResult{}, fmt.Errorf("mirror %q of project %s: %w; raise push_verify_timeout or fix the command",
		r.p.Quality.Mirror, r.p.Name, err)
}

// git runs git in p's checkout.
func (r mirrorRun) git(ctx context.Context, args ...string) error {
	argv := append([]string{gitProgram, "-C", r.p.Path}, args...)
	if _, err := r.runs.runner.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.GitLimit(args...)}); err != nil {
		return fmt.Errorf("mirror of project %s: git %s: %w", r.p.Name, strings.Join(args, " "), err)
	}
	return nil
}

func (m *mirrorRuns) lock(path string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.locks[path]
	if !ok {
		l = &sync.Mutex{}
		m.locks[path] = l
	}
	return l
}

// mirrorLog is the end of a failed mirror's output, stdout then stderr.
func mirrorLog(res runtime.Result, exit *runtime.ExitError) string {
	out := strings.TrimSpace(strings.TrimSpace(string(res.Stdout)) + "\n" + strings.TrimSpace(string(res.Stderr)))
	if out == "" {
		out = fmt.Sprintf("exit %d", exit.Code)
	}
	if len(out) > mirrorLogMax {
		out = out[len(out)-mirrorLogMax:]
	}
	return out
}
