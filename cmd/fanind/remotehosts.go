package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/worktree"
)

// mirrorFetchSpec makes a plain `git fetch origin <branch>` in a bare mirror update refs/remotes/origin.
const mirrorFetchSpec = "+refs/heads/*:refs/remotes/origin/*"

// The git subcommands hostGit sends through the mirror, besides fetch and remote.
const (
	gitPush     = "push"
	gitLsRemote = "ls-remote"
	gitRemotes  = "remote"
	forceFlag   = "--force"
)

// skillStage is the prefix of the temp directory a remote run's skills are built in.
const skillStage = "fanin-skills-"

// remoteWarning is logged at start per worker host until host health and remote reaping are built.
const remoteWarning = "fanind: remote worker host in use without health gate: starts are not held while it is down, " +
	"and the run directories of finished runs stay on it"

// errHostGit is a git push in a remote worktree that is not the plain branch push fanind makes.
var errHostGit = errors.New("fanind: git push not supported in a remote worktree")

func isRemote(p config.Project) bool { return p.Host != "" && p.Host != config.HostLocal }

// hostRunners resolves a worker host's name to its ssh runner, for the worktrees and the verify tier.
func hostRunners(live config.Source, base runtime.Runner) func(name string) (runtime.Runner, error) {
	hosts := pushHosts(live, base)
	return func(name string) (runtime.Runner, error) {
		h, err := hosts(name)
		if err != nil {
			return nil, err
		}
		return h.Runner, nil
	}
}

// remoteHosts are the worker hosts of cfg's loop: fanin projects for the run files; one without a runner is left out and
// its projects are refused (RH-11).
func remoteHosts(cfg config.Config, base runtime.Runner) map[string]sched.RemoteHost {
	out, runners := map[string]sched.RemoteHost{}, hostRunners(cfg, base)
	for _, t := range tunnelHosts(cfg) {
		r, err := runners(t.Name)
		if fsys, ok := r.(sched.HostFS); err == nil && ok {
			h := cfg.Hosts[t.Name]
			out[t.Name] = sched.RemoteHost{FS: fsys, FaninPath: h.FaninPath, Workdir: h.Workdir, TunnelPort: h.TunnelPort}
		}
	}
	return out
}

// wiredHosts names the hosts of remotes and logs what fanind does not do on them yet.
func wiredHosts(remotes map[string]sched.RemoteHost, log *slog.Logger) map[string]bool {
	out := map[string]bool{}
	for name := range remotes {
		out[name] = true
		log.Warn(remoteWarning, "host", name)
	}
	return out
}

// projectAt is the loop: fanin project whose clone or worktree dir is, the longest match first; false when none is.
func projectAt(cfg config.Config, dir string) (config.Project, bool) {
	var found config.Project
	best := 0
	for _, p := range faninProjects(cfg) {
		n := 0
		switch root := p.TreeRoot(); {
		case dir == p.Path || strings.HasPrefix(dir, p.Path+"/"):
			n = len(p.Path) + 1
		case strings.HasPrefix(dir, root):
			n = len(root)
		}
		if n > best {
			found, best = p, n
		}
	}
	return found, best > 0
}

// hostGit runs a command of fanind's own git work where its worktree is. On a worker host, whose clone has no origin,
// a push, fetch or read of origin goes through the project's mirror (RH-39).
type hostGit struct {
	local    runtime.Runner
	live     config.Source
	hosts    func(name string) (runtime.Runner, error)
	delivery sched.BranchDelivery
}

var _ runtime.Runner = hostGit{}

func newHostGit(live config.Source, st sched.OpenSource, fg *forges) hostGit {
	return hostGit{local: fg.runner, live: live, hosts: hostRunners(live, fg.runner), delivery: pushDelivery(live, st, fg)}
}

// Run runs cmd locally unless its directory belongs to a remote project.
func (g hostGit) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	dir := cmd.Dir
	if dir == "" {
		if i := slices.IndexFunc(cmd.Argv, path.IsAbs); i >= 0 {
			dir = cmd.Argv[i]
		}
	}
	p, ok := projectAt(g.live.Current(), dir)
	if !ok || !isRemote(p) {
		return g.local.Run(ctx, cmd)
	}
	if cmd.Argv[0] == gitProgram {
		args := cmd.Argv[1:]
		if len(args) > 2 && args[0] == "-C" {
			args = args[2:]
		}
		switch args[0] {
		case gitPush:
			return runtime.Result{}, g.push(ctx, p, dir, args)
		case gitFetch:
			return runtime.Result{}, g.fetch(ctx, p, dir, args)
		case gitLsRemote, gitRemotes:
			return g.local.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram, "-C", g.delivery.Mirror(p)}, args...),
				Timeout: cmd.Timeout})
		}
	}
	r, err := g.hosts(p.Host)
	if err != nil {
		return runtime.Result{}, err
	}
	return r.Run(ctx, cmd)
}

// push delivers `push ... origin <src>:refs/heads/<branch>` from the worktree through the mirror.
func (g hostGit) push(ctx context.Context, p config.Project, tree string, args []string) error {
	src, branch, ok := strings.Cut(args[len(args)-1], ":"+headsPrefix)
	if !ok || src == "" || branch == "" || strings.HasPrefix(src, "+") || slices.Contains(args, forceFlag) {
		return fmt.Errorf("%w: git %s in %s; push one ref to refs/heads/<branch> without force", errHostGit,
			strings.Join(args, " "), tree)
	}
	return g.delivery.PushTree(ctx, p, tree, src, branch)
}

// fetch feeds the named branches of origin, else the worktree's own one, and the base to the host's clone.
func (g hostGit) fetch(ctx context.Context, p config.Project, tree string, args []string) error {
	if g.delivery.Feed == nil {
		return fmt.Errorf("%w: project %s on host %s", sched.ErrNoBaseFeed, p.Name, p.Host)
	}
	var branches []string
	for _, a := range args[1:] {
		if a != mirrorRemote && a != p.Base && !strings.HasPrefix(a, "-") {
			branches = append(branches, a)
		}
	}
	if len(branches) == 0 && !slices.Contains(args, p.Base) {
		r, err := g.hosts(p.Host)
		if err != nil {
			return err
		}
		head, err := sched.GitBranchWork{Runner: r}.Head(ctx, tree)
		if err != nil {
			return err
		}
		branches = []string{head}
	}
	return g.delivery.Feed.Feed(ctx, p, p.Base, branches...)
}

// mirrorFeed is the sched.BaseFeed: the mirror's feeder, whose mirror then takes plain fetches as a checkout does.
type mirrorFeed struct {
	*mirror.Feeder
	mu    sync.Mutex
	ready map[string]bool
}

var _ sched.BaseFeed = (*mirrorFeed)(nil)

func newMirrorFeed(live config.Source, local runtime.Runner, dir func(config.Project) string) *mirrorFeed {
	return &mirrorFeed{Feeder: &mirror.Feeder{Local: local, Host: pushHosts(live, local), Dir: dir}, ready: map[string]bool{}}
}

// Feed feeds the refs and sets the mirror's fetch refspec once per fanind run.
func (f *mirrorFeed) Feed(ctx context.Context, p config.Project, base string, branches ...string) error {
	if err := f.Feeder.Feed(ctx, p, base, branches...); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	dir := f.Dir(p)
	if f.ready[dir] {
		return nil
	}
	if _, err := f.Local.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", dir, "config", "remote.origin.fetch", mirrorFetchSpec},
		Timeout: runtime.GitTimeout}); err != nil {
		return fmt.Errorf("fanind: set the fetch refspec of the mirror %s: %w; make it writable", dir, err)
	}
	f.ready[dir] = true
	return nil
}

// treeRunner runs git in a run's worktree, on the worker host of a remote one.
func (f *forges) treeRunner() runtime.Runner {
	if f.trees == nil {
		return f.runner
	}
	return f.trees
}

// hostTrees are the run worktrees where the project runs; a review worktree is always on the control host.
type hostTrees struct {
	*worktree.Maker
	forges *forges
}

var _ sched.Worktrees = hostTrees{}

// RemoveDetached removes a review worktree of p on the control host.
func (t hostTrees) RemoveDetached(ctx context.Context, p config.Project, tree string) error {
	c, err := t.forges.control(p)
	if err != nil {
		return err
	}
	return t.Maker.RemoveDetached(ctx, c, tree)
}

// hostSkills provisions a run's skills where its worktree is.
type hostSkills struct {
	skillProvisioner
	live  config.Source
	files sched.Files
}

// Provision builds the skills here and, for a remote worktree, copies them beside it on the host (RH-11).
func (s hostSkills) Provision(ctx context.Context, tree string, names ...string) (dir string, err error) {
	p, ok := projectAt(s.live.Current(), tree)
	if !ok || !isRemote(p) {
		return s.skillProvisioner.Provision(ctx, tree, names...)
	}
	tmp, err := os.MkdirTemp("", skillStage)
	if err != nil {
		return "", fmt.Errorf("fanind: stage the skills of %s: %w", tree, err)
	}
	defer func() {
		if rerr := os.RemoveAll(tmp); rerr != nil {
			err = errors.Join(err, fmt.Errorf("fanind: remove the skill stage %s: %w; delete it by hand", tmp, rerr))
		}
	}()
	dir, err = s.skillProvisioner.Provision(ctx, filepath.Join(tmp, "run"), names...)
	if err != nil {
		return "", err
	}
	return s.files.CopySkills(ctx, p, dir, tree)
}

// RemoveLegacy skips a remote worktree: no fanin version ever wrote skills into one.
func (s hostSkills) RemoveLegacy(ctx context.Context, log *slog.Logger, tree string) error {
	if p, ok := projectAt(s.live.Current(), tree); ok && isRemote(p) {
		return nil
	}
	return s.skillProvisioner.RemoveLegacy(ctx, log, tree)
}
