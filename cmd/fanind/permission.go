package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/permission"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// errNoProject is a permission prompt of a run whose project is no longer configured.
var errNoProject = errors.New("fanind: project is not configured")

// usePermissions gives the hooks the service that approves a worker's permission prompts from its project's allowlist
// and the move and delete forms, asks the owner about the rest and denies an unanswered one by rule (PM-3, PM-4,
// PM-10 to PM-14); open questions past their deadline are denied at start-up.
func usePermissions(ctx context.Context, cfg config.Source, reports *report.Service, st *store.Store,
	svc *owner.Service, fg *forges, log *slog.Logger, d deps) error {
	allow := func(project string) ([]string, bool) {
		p, ok := cfg.Current().Project(project)
		return p.Permissions.Allow, ok
	}
	p, err := permission.New(permission.Deps{Allow: allow, Runs: reports, Questions: svc, Store: st, Clock: d.clock,
		Places: runPlaces(cfg, st, runTempOf(cfg, d), hostRunners(cfg, runnerOf(d)), baseFileOf(fg)), Log: log})
	if err != nil {
		return err
	}
	if err := p.Resume(ctx); err != nil {
		return err
	}
	reports.UsePermissions(p)
	return nil
}

// runPlaces names a run's worktree, temp directory and guarded globs, and resolves its paths on the run's host.
func runPlaces(cfg config.Source, st *store.Store, temp sched.RunTemp, hosts func(string) (runtime.Runner, error),
	read baseFile) func(
	context.Context, model.Run, model.Task, string) (allowrule.Places, allowrule.Host, error) {
	tree := sched.WorktreeOf(st)
	return func(ctx context.Context, run model.Run, task model.Task,
		cwd string) (allowrule.Places, allowrule.Host, error) {
		base, ok := cfg.Current().Project(task.Project)
		if !ok {
			return allowrule.Places{}, allowrule.Host{}, fmt.Errorf("%w: %q of task %s", errNoProject, task.Project, task.ID)
		}
		guarded, err := guardedGlobs(ctx, base, read)
		if err != nil {
			return allowrule.Places{}, allowrule.Host{}, err
		}
		p := sched.OnTaskHost(base, task)
		pl := allowrule.Places{Cwd: cwd, Guarded: guarded}
		if pl.Worktree, _, err = tree(ctx, p, task, run.Hint); err != nil {
			return allowrule.Places{}, allowrule.Host{}, err
		}
		if temp != nil {
			if pl.Scratch, err = temp.Make(ctx, p.Host, run.ID, ""); err != nil {
				return allowrule.Places{}, allowrule.Host{}, err
			}
		}
		if p.Host == "" || p.Host == config.HostLocal {
			return pl, allowrule.Local, nil
		}
		r, err := hosts(p.Host)
		if err != nil {
			return allowrule.Places{}, allowrule.Host{}, err
		}
		return pl, allowrule.OnHost(r), nil
	}
}

// baseFile reads a file of a project's base branch; any error, a missing file too, refuses every move form.
type baseFile func(ctx context.Context, p config.Project, path string) ([]byte, error)

// errNoForge is an owner-path list fanind has no forge to read from.
var errNoForge = errors.New("fanind: no forge reads the base branch")

// baseFileOf reads path of p's base branch through p's forge, as the gate reads the owner-path list.
func baseFileOf(f *forges) baseFile {
	return func(ctx context.Context, p config.Project, path string) ([]byte, error) {
		if f == nil {
			return nil, fmt.Errorf("%w: %s of %s", errNoForge, path, p.Name)
		}
		client, _, err := f.res.For(p.Name)
		if err != nil {
			return nil, err
		}
		fr, ok := client.(forge.FileReader)
		if !ok {
			return nil, fmt.Errorf("%w: %s of %s; the forge cannot read repo files", errNoForge, path, p.Name)
		}
		repo, err := f.repo(ctx, p)
		if err != nil {
			return nil, err
		}
		return fr.File(ctx, repo, p.Base, path)
	}
}

// nestedClaude is every agent settings directory below the worktree root, which ProtectedPaths names only at the root.
const nestedClaude = "**/.claude/"

// guardedGlobs are the paths no move form touches: the built-in guard lists, the secret-like paths, every .claude
// directory, the release files, quality.guard_paths and the owner-path list with the list itself, read from the base
// branch; a list that cannot be read or parsed is an error.
func guardedGlobs(ctx context.Context, p config.Project, read baseFile) ([]string, error) {
	out := slices.Concat(pathglob.WorkflowDirs, pathglob.CIGuardPaths, pathglob.ProtectedPaths, pathglob.VerifyScripts,
		scope.SecretLike, []string{nestedClaude}, sched.ReleaseFiles)
	for _, g := range sched.ReleaseFiles {
		out = append(out, g+"/**") // a settings pattern that matches a directory denies the files below it too
	}
	if p.Quality != nil {
		out = append(out, p.Quality.GuardPaths...)
	}
	name := p.Gate.OwnerPathsFile
	if name == "" {
		return out, nil
	}
	body, err := read(ctx, p, name)
	if err != nil {
		return nil, fmt.Errorf("fanind: read gate.owner_paths_file %q of %s on %s: %w; "+
			"add the file to the base branch or drop the key", name, p.Name, p.Base, err)
	}
	globs, err := gate.ParseOwnerPaths(body)
	if err != nil {
		return nil, fmt.Errorf("fanind: gate.owner_paths_file %q of %s: %w", name, p.Name, err)
	}
	return append(append(out, name), globs...), nil
}
