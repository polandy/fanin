package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// ErrTreeHost is a worktree or clone of a project whose host cannot be told; nothing runs on a guess (LD-14).
var ErrTreeHost = errors.New("sched: cannot tell the host of the directory")

// OnTaskHost is p on the host of task: the one task keeps, else the project's. Every step for a task or its run takes
// its project from here once, before it uses the host (docs/dev/spec/kept-host.md, LD-14).
func OnTaskHost(p config.Project, task model.Task) config.Project {
	return onHost(p, task.Host)
}

// onHost is p on host, the project's own for an empty one. It is the one place that binds a project to a host of its
// list, so what differs per host is set here.
func onHost(p config.Project, host string) config.Project {
	p.Host = cmp.Or(host, p.Host)
	return p
}

// hostName is the host of p by its written-out name.
func hostName(p config.Project) string { return cmp.Or(p.Host, config.HostLocal) }

// onHostOf is OnTaskHost for a step that has only the ID of its task.
func (d *Deps) onHostOf(ctx context.Context, p config.Project, id model.TaskID) (config.Project, error) {
	task, err := d.Store.Task(ctx, id)
	if err != nil {
		return p, fmt.Errorf("sched: read task %s for its host: %w", id, err)
	}
	return OnTaskHost(p, task), nil
}

// startOn is p on the host the next run of task starts on: the kept one, else the host of the open worktree that has
// the branch task continues, else the project's (LD-14).
func (d *Deps) startOn(ctx context.Context, p config.Project, task model.Task) (config.Project, error) {
	host, err := d.keptHost(ctx, p, task)
	if err != nil {
		return p, err
	}
	return onHost(p, host), nil
}

// keptHost is the host the next run of task must start on: the kept one, else the host of the open worktree that has
// the branch task continues; empty when the task is free to go to any host of p (LD-14).
func (d *Deps) keptHost(ctx context.Context, p config.Project, task model.Task) (string, error) {
	if task.Host != "" || task.Branch == "" {
		return task.Host, nil
	}
	host, err := d.Store.BranchHost(ctx, p.Name, task.Branch, task.ID)
	if err != nil {
		return "", fmt.Errorf("sched: read the host of branch %s for task %s: %w", task.Branch, task.ID, err)
	}
	return host, nil
}

// startHold is why the host of task's next run holds its start, "" when it does not. A kept host the config no longer
// names holds the task there: it is never moved (RH-31, LD-14). A task free to go to any of several hosts is held only
// when none of them is up (LD-12).
func (d *Deps) startHold(ctx context.Context, p config.Project, task model.Task) (string, error) {
	kept, err := d.keptHost(ctx, p, task)
	if err != nil {
		return "", err
	}
	if kept == "" {
		return d.projectHold(p), nil
	}
	at := onHost(p, kept)
	if _, ok := d.Config.Hosts[at.Host]; !ok && isRemote(at) && !slices.Contains(p.HostNames(), at.Host) {
		return model.HostNotConfigured(at.Host), nil
	}
	return d.hostHold(at), nil
}

// startHolds is startHold for each of tasks.
func (d *Deps) startHolds(ctx context.Context, p config.Project, tasks []model.Task) (map[model.TaskID]string, error) {
	out := make(map[model.TaskID]string, len(tasks))
	for _, t := range tasks {
		why, err := d.startHold(ctx, p, t)
		if err != nil {
			return nil, err
		}
		out[t.ID] = why
	}
	return out, nil
}

// hostsHold reports whether a host holds the start of every queued task of tasks; without one the project's host
// decides (RH-31).
func (d *Deps) hostsHold(ctx context.Context, p config.Project, tasks []model.Task) (bool, error) {
	queued := false
	for _, t := range tasks {
		if t.State != model.TaskQueued {
			continue
		}
		queued = true
		if why, err := d.startHold(ctx, p, t); err != nil || why == "" {
			return false, err
		}
	}
	return queued || d.projectHold(p) != "", nil
}

// TreeSource reads the open worktrees and the tasks that own them; *store.Store is the real one.
type TreeSource interface {
	OpenSource
	TreeOwner(ctx context.Context, dir string) (model.Task, bool, error)
}

// TreeOwner is the project of the task whose open worktree is dir or holds it, on that task's host; false when no
// task owns dir.
type TreeOwner func(ctx context.Context, dir string) (config.Project, bool, error)

// TreeOwnerOf reads the owners through src; an owner whose project is not configured is ErrTreeHost.
func TreeOwnerOf(cfg config.Source, src TreeSource) TreeOwner {
	return func(ctx context.Context, dir string) (config.Project, bool, error) {
		task, ok, err := src.TreeOwner(ctx, dir)
		if err != nil || !ok {
			return config.Project{}, false, err
		}
		p, ok := cfg.Current().Project(task.Project)
		if !ok {
			return config.Project{}, false, fmt.Errorf("%w: %s is a worktree of task %s, whose project %q is not configured; "+
				"add the project or remove the worktree by hand", ErrTreeHost, dir, task.ID, task.Project)
		}
		return OnTaskHost(p, task), true, nil
	}
}

// HostedRunner is a runner that can be bound to a project's host, for git in the clone, whose path is the same on
// every host.
type HostedRunner interface {
	runtime.Runner
	On(p config.Project) runtime.Runner
}

// RunnerOn is r bound to p's host; a runner with one host is itself.
func RunnerOn(r runtime.Runner, p config.Project) runtime.Runner {
	if h, ok := r.(HostedRunner); ok {
		return h.On(p)
	}
	return r
}
