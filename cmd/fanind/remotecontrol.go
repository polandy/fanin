package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/triage"
	"github.com/polandy/fanin/internal/worktree"
)

// home is p on the project's first host: what fanind reads for itself stays there, wherever the task at hand runs (LD-14).
func (f *forges) home(p config.Project) config.Project {
	if f.live == nil {
		return p
	}
	if own, ok := f.live.Current().Project(p.Name); ok {
		p.Host = own.Host
	}
	return p.OnHost(p.Host)
}

// control is p as the control host sees it: a remote project's clone is its mirror here (RH-38).
func (f *forges) control(p config.Project) (config.Project, error) {
	p = f.home(p)
	if !isRemote(p) {
		return p, nil
	}
	dir, err := f.originDir(p)
	if err != nil {
		return config.Project{}, err
	}
	p.Path, p.Host, p.WorktreeDir, p.HostPaths = dir, config.HostLocal, "", nil
	return p, nil
}

// baseTreeDir holds the base checkouts of a mirror, inside the bare repo so no other project's mirror can share a name.
const baseTreeDir = "fanin-base"

const baseTreePerm = 0o700

// baseTrees checks out origin's current base of a remote project beside its mirror, one tree per headless run, as a
// bare mirror has no files to read (RH-38).
type baseTrees struct {
	forges *forges
	trees  *worktree.Maker
	log    *slog.Logger

	mu    sync.Mutex
	repos map[string]*baseLock
}

// baseLock serializes the fetches and checkouts of one mirror.
type baseLock struct {
	mu    sync.Mutex
	swept bool
}

func newBaseTrees(fg *forges, runner runtime.Runner, log *slog.Logger) *baseTrees {
	return &baseTrees{forges: fg, trees: worktree.New(runner), log: log, repos: map[string]*baseLock{}}
}

func (b *baseTrees) repo(dir string) *baseLock {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.repos[dir] == nil {
		b.repos[dir] = &baseLock{}
	}
	return b.repos[dir]
}

// add fetches origin's base of p and checks it out detached; done removes the tree.
func (b *baseTrees) add(ctx context.Context, p config.Project) (tree string, done func(), err error) {
	c, err := b.forges.control(p)
	if err != nil {
		return "", nil, err
	}
	r := b.repo(c.Path)
	r.mu.Lock()
	defer r.mu.Unlock()
	root := filepath.Join(c.Path, baseTreeDir)
	if !r.swept {
		if err := b.sweep(ctx, c, root); err != nil {
			return "", nil, err
		}
		r.swept = true
	}
	ref := "refs/remotes/" + mirrorRemote + "/" + p.Base
	if err := b.git(ctx, c, gitFetch, "--quiet", mirrorRemote, "+"+headsPrefix+p.Base+":"+ref); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(root, baseTreePerm); err != nil {
		return "", nil, fmt.Errorf("fanind: make %s: %w; make the mirror writable", root, err)
	}
	if tree, err = os.MkdirTemp(root, "run-"); err != nil {
		return "", nil, fmt.Errorf("fanind: make a base checkout in %s: %w; make the mirror writable", root, err)
	}
	done = func() { b.remove(context.WithoutCancel(ctx), c, r, tree) }
	if err := b.git(ctx, c, "worktree", "add", "--quiet", "--detach", tree, ref); err != nil {
		return "", nil, errors.Join(err, b.trees.RemoveDetached(context.WithoutCancel(ctx), c, tree))
	}
	return tree, done, nil
}

func (b *baseTrees) remove(ctx context.Context, c config.Project, r *baseLock, tree string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := b.trees.RemoveDetached(ctx, c, tree); err != nil {
		b.log.WarnContext(ctx, "fanind: base checkout left over; the next start removes it", "project", c.Name, "dir", tree, "err", err)
	}
}

// sweep removes the checkouts a stopped fanind left in root.
func (b *baseTrees) sweep(ctx context.Context, c config.Project, root string) error {
	left, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("fanind: list the base checkouts in %s: %w; make it readable", root, err)
	}
	for _, e := range left {
		if err := b.trees.RemoveDetached(ctx, c, filepath.Join(root, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (b *baseTrees) git(ctx context.Context, c config.Project, args ...string) error {
	if _, err := b.forges.runner.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram, "-C", c.Path}, args...),
		Timeout: runtime.GitLimit(args...)}); err != nil {
		return fmt.Errorf("fanind: check out origin/%s of project %s in %s: %w", c.Base, c.Name, c.Path, err)
	}
	return nil
}

// controlDirs gives the headless kinds the control-side directory of a project (RH-38).
type controlDirs struct {
	live  config.Source
	bases *baseTrees
}

// remote is the project named name when it runs on a worker host.
func (c controlDirs) remote(name string) (config.Project, bool) {
	p, ok := c.live.Current().Project(name)
	return p, ok && isRemote(p)
}

// here is dir for a headless run on this host: with host_paths the project's clone here, as dir may be that of the
// host of the task at hand.
func (c controlDirs) here(name, dir string) string {
	if p, ok := c.live.Current().Project(name); ok && len(p.HostPaths) > 0 {
		return p.Path
	}
	return dir
}

// inBase calls run with dir, or for a remote project with a checkout of origin's base that lasts for the call.
func inBase[T any](ctx context.Context, c controlDirs, project, dir string, run func(dir string) (T, error)) (T, error) {
	p, ok := c.remote(project)
	if !ok {
		return run(c.here(project, dir))
	}
	tree, done, err := c.bases.add(ctx, p)
	if err != nil {
		var none T
		return none, err
	}
	defer done()
	return run(tree)
}

type controlPicker struct {
	sched.Picker
	dirs controlDirs
}

func (c controlPicker) Pick(ctx context.Context, req pick.Request) (pick.Result, error) {
	return inBase(ctx, c.dirs, req.Project, req.Dir, func(dir string) (pick.Result, error) {
		req.Dir = dir
		return c.Picker.Pick(ctx, req)
	})
}

type controlPlanner struct {
	sched.Planner
	dirs controlDirs
}

// Plan plans in the base checkout; the mirror's own refs/heads/<base> is never updated, so the base is origin's.
func (c controlPlanner) Plan(ctx context.Context, req plan.Request) (plan.Result, error) {
	if _, ok := c.dirs.remote(req.Project); ok {
		req.Base = mirrorRemote + "/" + req.Base
	}
	return inBase(ctx, c.dirs, req.Project, req.Dir, func(dir string) (plan.Result, error) {
		req.Dir = dir
		return c.Planner.Plan(ctx, req)
	})
}

type controlTriager struct {
	sched.Triager
	dirs controlDirs
}

func (c controlTriager) Triage(ctx context.Context, req triage.Request) (triage.Result, error) {
	return inBase(ctx, c.dirs, req.Project, req.Dir, func(dir string) (triage.Result, error) {
		req.Dir = dir
		return c.Triager.Triage(ctx, req)
	})
}

type controlPreGo struct {
	sched.PreGoCheck
	dirs controlDirs
}

// Run hands the check the mirror: it adds its own worktree of the PR's head there.
func (c controlPreGo) Run(ctx context.Context, req hook.PreGoRequest) (string, error) {
	if p, ok := c.dirs.remote(req.Project); ok {
		m, err := c.dirs.bases.forges.control(p)
		if err != nil {
			return "", err
		}
		req.Path = m.Path
	} else {
		req.Path = c.dirs.here(req.Project, req.Path)
	}
	return c.PreGoCheck.Run(ctx, req)
}

// trackedFiles lists a project's tracked files: git ls-files of a local checkout, the mirror's base of a remote one.
func trackedFiles(fg *forges, local intake.TrackedFiles) intake.TrackedFiles {
	return func(ctx context.Context, p config.Project) ([]string, error) {
		if fg == nil || !isRemote(p) {
			return local(ctx, p)
		}
		return fg.BaseFiles(ctx, p)
	}
}

const gitLsTree = "ls-tree"

// baseTree reads repo files of origin's base in a bare mirror, for the scope check of a remote project.
type baseTree struct {
	runner   runtime.Runner
	dir, ref string
}

func (b baseTree) git(ctx context.Context, args ...string) (string, error) {
	res, err := b.runner.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram, "-C", b.dir}, args...), Timeout: runtime.GitTimeout})
	if err != nil {
		return "", fmt.Errorf("fanind: read %s of the mirror %s: %w", b.ref, b.dir, err)
	}
	return string(res.Stdout), nil
}

// blobs maps the files git ls-tree lists for name, a file or a directory with a trailing slash, by base name.
func (b baseTree) blobs(ctx context.Context, name string) ([]string, error) {
	out, err := b.git(ctx, gitLsTree, b.ref, "--", name)
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.Lines(out) {
		meta, file, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if ok && strings.Contains(meta, " blob ") {
			names = append(names, path.Base(file))
		}
	}
	if out == "" {
		return nil, fmt.Errorf("fanind: %s on %s in %s: %w", name, b.ref, b.dir, fs.ErrNotExist)
	}
	return names, nil
}

// Read returns a repo file; one the base lacks is fs.ErrNotExist.
func (b baseTree) Read(ctx context.Context, name string) ([]byte, error) {
	if _, err := b.blobs(ctx, name); err != nil {
		return nil, err
	}
	out, err := b.git(ctx, "show", b.ref+":"+name)
	return []byte(out), err
}

// List returns the file names of a repo directory; one the base lacks is fs.ErrNotExist.
func (b baseTree) List(ctx context.Context, dir string) ([]string, error) {
	return b.blobs(ctx, strings.TrimSuffix(dir, "/")+"/")
}
