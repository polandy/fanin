package main

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/triage"
)

// control is p as the control host sees it: a remote project's clone is its mirror here (RH-38).
func (f *forges) control(p config.Project) (config.Project, error) {
	if !isRemote(p) {
		return p, nil
	}
	dir, err := f.originDir(p)
	if err != nil {
		return config.Project{}, err
	}
	p.Path, p.Host, p.WorktreeDir = dir, config.HostLocal, ""
	return p, nil
}

// controlDirs gives the headless kinds the control-side directory of a project (RH-38).
type controlDirs struct {
	live   config.Source
	forges *forges
}

func (c controlDirs) dir(project, dir string) (string, error) {
	p, ok := c.live.Current().Project(project)
	if !ok || !isRemote(p) {
		return dir, nil
	}
	return c.forges.originDir(p)
}

type controlPicker struct {
	sched.Picker
	dirs controlDirs
}

func (c controlPicker) Pick(ctx context.Context, req pick.Request) (res pick.Result, err error) {
	if req.Dir, err = c.dirs.dir(req.Project, req.Dir); err != nil {
		return res, err
	}
	return c.Picker.Pick(ctx, req)
}

type controlPlanner struct {
	sched.Planner
	dirs controlDirs
}

func (c controlPlanner) Plan(ctx context.Context, req plan.Request) (res plan.Result, err error) {
	if req.Dir, err = c.dirs.dir(req.Project, req.Dir); err != nil {
		return res, err
	}
	return c.Planner.Plan(ctx, req)
}

type controlTriager struct {
	sched.Triager
	dirs controlDirs
}

func (c controlTriager) Triage(ctx context.Context, req triage.Request) (res triage.Result, err error) {
	if req.Dir, err = c.dirs.dir(req.Project, req.Dir); err != nil {
		return res, err
	}
	return c.Triager.Triage(ctx, req)
}

type controlPreGo struct {
	sched.PreGoCheck
	dirs controlDirs
}

func (c controlPreGo) Run(ctx context.Context, req hook.PreGoRequest) (out string, err error) {
	if req.Path, err = c.dirs.dir(req.Project, req.Path); err != nil {
		return "", err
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
