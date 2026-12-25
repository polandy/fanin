package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/permission"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// errNoProject is a permission prompt of a run whose project is no longer configured.
var errNoProject = errors.New("fanind: project is not configured")

// usePermissions gives the hooks the service that approves a worker's permission prompts from its project's allowlist
// and the move and delete forms, asks the owner about the rest and denies an unanswered one by rule (PM-3, PM-4,
// PM-10 to PM-14); open questions past their deadline are denied at start-up.
func usePermissions(ctx context.Context, cfg config.Source, reports *report.Service, st *store.Store, svc *owner.Service,
	log *slog.Logger, d deps) error {
	allow := func(project string) ([]string, bool) {
		p, ok := cfg.Current().Project(project)
		return p.Permissions.Allow, ok
	}
	p, err := permission.New(permission.Deps{Allow: allow, Runs: reports, Questions: svc, Store: st, Clock: d.clock,
		Places: runPlaces(cfg, st, runTempOf(cfg, d), hostRunners(cfg, runnerOf(d))), Log: log})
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
func runPlaces(cfg config.Source, st *store.Store, temp sched.RunTemp, hosts func(string) (runtime.Runner, error)) func(
	context.Context, model.Run, model.Task, string) (allowrule.Places, allowrule.Resolve, error) {
	tree := sched.WorktreeOf(st)
	return func(ctx context.Context, run model.Run, task model.Task, cwd string) (allowrule.Places, allowrule.Resolve, error) {
		base, ok := cfg.Current().Project(task.Project)
		if !ok {
			return allowrule.Places{}, nil, fmt.Errorf("%w: %q of task %s", errNoProject, task.Project, task.ID)
		}
		guarded, err := guardedGlobs(base)
		if err != nil {
			return allowrule.Places{}, nil, err
		}
		p := sched.OnTaskHost(base, task)
		pl := allowrule.Places{Cwd: cwd, Guarded: guarded}
		if pl.Worktree, _, err = tree(ctx, p, task, run.Hint); err != nil {
			return allowrule.Places{}, nil, err
		}
		if temp != nil {
			if pl.Scratch, err = temp.Make(ctx, p.Host, run.ID, ""); err != nil {
				return allowrule.Places{}, nil, err
			}
		}
		if p.Host == "" || p.Host == config.HostLocal {
			return pl, allowrule.LocalResolve, nil
		}
		r, err := hosts(p.Host)
		if err != nil {
			return allowrule.Places{}, nil, err
		}
		return pl, allowrule.HostResolve(r), nil
	}
}

// guardedGlobs are the paths no move form touches: the built-in guard lists, quality.guard_paths and the owner-path
// list with the list itself, read from the project's checkout; an unreadable list is an error.
func guardedGlobs(p config.Project) ([]string, error) {
	out := slices.Concat(pathglob.WorkflowDirs, pathglob.CIGuardPaths, pathglob.ProtectedPaths, pathglob.VerifyScripts)
	if p.Quality != nil {
		out = append(out, p.Quality.GuardPaths...)
	}
	name := p.Gate.OwnerPathsFile
	if name == "" {
		return out, nil
	}
	out = append(out, name)
	body, err := os.ReadFile(filepath.Join(p.Path, name))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fanind: read gate.owner_paths_file %q of %s: %w", name, p.Name, err)
	}
	globs, err := gate.ParseOwnerPaths(body)
	if err != nil {
		return nil, fmt.Errorf("fanind: gate.owner_paths_file %q of %s: %w", name, p.Name, err)
	}
	return append(out, globs...), nil
}
