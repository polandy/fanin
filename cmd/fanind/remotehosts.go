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

	"github.com/polandy/fanin/internal/cleanup"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/model"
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

// remoteWarning is logged at start per worker host until remote reaping is built.
const remoteWarning = "fanind: remote worker host in use: the run directories of finished runs stay on it"

// errHostGit is a git push in a remote worktree that is not the plain branch push fanind makes.
var errHostGit = errors.New("fanind: git push not supported in a remote worktree")

// errNoMirrorDir is a project on a worker host whose mirror directory is not known.
var errNoMirrorDir = errors.New("fanind: project has no mirror")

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

// hostAt is the project of the task that owns dir, on that task's host; false for a directory no task owns, which is
// on this host. The path alone never names a host: in a project with a worker host in its list it is an error (LD-14).
func hostAt(ctx context.Context, live config.Source, owner sched.TreeOwner, dir string) (config.Project, bool, error) {
	if dir == "" {
		return config.Project{}, false, nil
	}
	p, ok, err := owner(ctx, dir)
	if err != nil || ok {
		return p, ok, err
	}
	for _, p := range faninProjects(live.Current()) {
		if len(p.RemoteHosts()) > 0 && slices.ContainsFunc(p.HostNames(), func(h string) bool {
			on := p.OnHost(h)
			return dir == on.Path || strings.HasPrefix(dir, on.Path+"/") || strings.HasPrefix(dir, on.TreeRoot())
		}) {
			return config.Project{}, false, fmt.Errorf("%w: %s is a path of project %s on every host and no open worktree of a "+
				"task; name the host of a call in the clone", sched.ErrTreeHost, dir, p.Name)
		}
	}
	return config.Project{}, false, nil
}

// hostGit runs a command of fanind's own git work on the host of the task that owns its worktree, or on the one On
// names for the clone. On a worker host, whose clone has no origin,
// a push, fetch or read of origin goes through the project's mirror (RH-39).
type hostGit struct {
	local    runtime.Runner
	live     config.Source
	hosts    func(name string) (runtime.Runner, error)
	delivery sched.BranchDelivery
	owner    sched.TreeOwner
	// at is the project whose host every command runs on; nil asks owner.
	at *config.Project
}

var (
	_ sched.HostedRunner = hostGit{}
	_ sched.OriginRunner = hostGit{}
)

// On is g with every command on p's host.
func (g hostGit) On(p config.Project) runtime.Runner {
	g.at = &p
	return g
}

func newHostGit(live config.Source, st sched.TreeSource, fg *forges) hostGit {
	return hostGit{local: fg.runner, live: live, owner: sched.TreeOwnerOf(live, st), hosts: hostRunners(live, fg.runner), delivery: pushDelivery(live, st, fg)}
}

// Run runs cmd locally unless its directory is on a worker host.
func (g hostGit) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	dir := cmd.Dir
	if dir == "" {
		if i := slices.IndexFunc(cmd.Argv, path.IsAbs); i >= 0 {
			dir = cmd.Argv[i]
		}
	}
	p, err := g.projectOf(ctx, dir)
	if err != nil {
		return runtime.Result{}, err
	}
	if !isRemote(p) {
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

// OriginOf is the project's mirror for a tree on a worker host, whose fetch would move the refs of the host's clone;
// "" for a tree here (SCENARIOS SC-49).
func (g hostGit) OriginOf(ctx context.Context, tree string) (string, runtime.Runner, error) {
	p, err := g.projectOf(ctx, tree)
	if err != nil || !isRemote(p) {
		return "", nil, err
	}
	dir := g.delivery.Mirror(p)
	if dir == "" {
		return "", nil, fmt.Errorf("%w: %s on host %s; wire the mirror directory", errNoMirrorDir, p.Name, p.Host)
	}
	return dir, g.delivery.Local, nil
}

// projectOf is the project a command in dir runs for, on its host; a zero one runs here.
func (g hostGit) projectOf(ctx context.Context, dir string) (config.Project, error) {
	if g.at != nil {
		return *g.at, nil
	}
	p, _, err := hostAt(ctx, g.live, g.owner, dir)
	return p, err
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

// hostCleaner cleans up after a merge in the clone on the host of the merged task.
type hostCleaner struct {
	git   hostGit
	forge cleanup.Forge
	rm    cleanup.Releaser
}

var _ sched.Cleaner = hostCleaner{}

// Cleanup cleans up after merged PR pr of task (SCENARIOS MG-7); p is on the task's host.
func (c hostCleaner) Cleanup(ctx context.Context, p config.Project, task model.TaskID, pr int) error {
	return cleanup.New(c.git.On(p), c.forge, c.rm).Cleanup(ctx, p, task, pr)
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
	owner sched.TreeOwner
	files sched.Files
}

// Provision builds the skills here and, for a remote worktree, copies them beside it on the host (RH-11).
func (s hostSkills) Provision(ctx context.Context, tree string, names ...string) (dir string, err error) {
	p, _, err := hostAt(ctx, s.live, s.owner, tree)
	if err != nil {
		return "", err
	}
	if !isRemote(p) {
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
	if p, _, err := hostAt(ctx, s.live, s.owner, tree); err != nil || isRemote(p) {
		return err
	}
	return s.skillProvisioner.RemoveLegacy(ctx, log, tree)
}
