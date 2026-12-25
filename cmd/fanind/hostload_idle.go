package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// errNoQueue is a project that lists a host but whose queue the scheduler has not published yet.
var errNoQueue = errors.New("the scheduler has published no queue of the project yet; it does on its next pass")

// busyDetailFmt is the detail of a host_idle that ends a stretch.
const busyDetailFmt = "Host %s: no longer idle: %d free places, %d tasks wait."

// idleDeps are the reads of the idle watch (docs/dev/spec/placement.md, The idle watch); without Queues it is off.
type idleDeps struct {
	// Queues is the scheduler's published queue of each project.
	Queues func() ([]model.ProjectQueue, error)
	// Unfit is why a task may not run on host whatever waits; nil allows every task.
	Unfit func(cfg config.Config, p config.Project, t model.Task, host string) sched.PlaceReason
	// Health is the health of a remote host; false, or nil, for one nobody probes.
	Health func(host string) (model.HostHealth, bool)
	// Held reports whether a drain or a deploy drain holds every start; nil holds none.
	Held func(ctx context.Context) (bool, error)
}

// idleEntry is the idle watch of one host, kept in memory only.
type idleEntry struct {
	// since is when free places and waiting work began; zero outside such a stretch.
	since time.Time
	cause hostload.IdleCause
	max   int
	// idle is set while the stretch has lasted hostload.IdleAfter, as of the last good tick.
	idle bool
	// recorded is set while the last written host_idle said idle, with its key and since.
	recorded bool
	recKey   hostload.IdleKey
	recSince time.Time
}

// idleDepsOf are the idle watch's reads in fanind: the scheduler's queues, the filters of a start, the host health and
// the drains.
func idleDepsOf(queues func() []model.ProjectQueue, loads *hostLoads, checks *hostChecks,
	health func(string) (model.HostHealth, bool), drains *drain.State) idleDeps {
	return idleDeps{
		Queues: func() ([]model.ProjectQueue, error) { return queues(), nil },
		Unfit: func(cfg config.Config, p config.Project, t model.Task, host string) sched.PlaceReason {
			d := sched.Deps{Config: cfg, HostPlatform: loads.Platform}
			if checks != nil {
				d.HostCheck = checks.Result
			}
			return d.Unfit(p, t, host)
		},
		Health: health,
		Held: func(ctx context.Context) (bool, error) {
			if drains.On() {
				return true, nil
			}
			dd, on, err := loads.d.Store.DeployDrain(ctx)
			if err != nil {
				return false, err
			}
			return on && loads.d.Clock.Now().Before(dd.Until), nil
		},
	}
}

// watchIdle turns the idle watch on with d; the loop's next tick reads it.
func (k *hostLoads) watchIdle(d idleDeps) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.idleD = d
}

// idleHosts are the hosts the loop: fanin projects of cfg list, sorted.
func idleHosts(cfg config.Config) []string {
	var out []string
	for _, p := range faninProjects(cfg) {
		names := p.HostNames()
		if len(names) == 0 {
			names = []string{config.HostLocal}
		}
		out = append(out, names...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// idleTick reads the queues and the runs once and moves the idle watch of every host (SCENARIOS LD-22). On an
// unreadable answer the host keeps the state of its last good tick (LD-29).
func (k *hostLoads) idleTick(ctx context.Context) {
	k.mu.Lock()
	d := k.idleD
	k.mu.Unlock()
	if d.Queues == nil {
		return
	}
	cfg, now := k.d.Config.Current(), k.d.Clock.Now()
	hosts := idleHosts(cfg)
	k.dropUnwatched(ctx, hosts, now)
	queues, err := d.Queues()
	if err != nil {
		k.idleFailed(ctx, hosts, fmt.Errorf("read the published queues: %w", err))
		return
	}
	runs, err := k.d.Store.HostRuns(ctx, now)
	if err != nil {
		k.idleFailed(ctx, hosts, fmt.Errorf("read the live runs: %w", err))
		return
	}
	held := false
	if d.Held != nil {
		if held, err = d.Held(ctx); err != nil {
			k.idleFailed(ctx, hosts, fmt.Errorf("read the drains: %w", err))
			return
		}
	}
	slots := map[string]int{}
	for _, r := range runs {
		if r.Slot {
			slots[cmp.Or(r.Host, model.LocalHost)]++
		}
	}
	byName := map[string]model.ProjectQueue{}
	for _, q := range queues {
		byName[q.Project] = q
	}
	for _, host := range hosts {
		in, err := k.idleHost(ctx, cfg, d, host, byName, slots[host])
		if err != nil {
			k.idleFailed(ctx, []string{host}, err)
			continue
		}
		c, ok := hostload.Idle(in)
		k.advance(ctx, host, c, ok && !held, in.MaxWorkers, now)
	}
}

// dropUnwatched ends the stretch of each host no loop: fanin project lists any more and forgets the host once no
// host_idle of it is owed (LD-27).
func (k *hostLoads) dropUnwatched(ctx context.Context, hosts []string, now time.Time) {
	k.mu.Lock()
	var gone []string
	for host := range k.idle {
		if !slices.Contains(hosts, host) {
			gone = append(gone, host)
		}
	}
	k.mu.Unlock()
	slices.Sort(gone)
	for _, host := range gone {
		k.advance(ctx, host, hostload.IdleCause{}, false, 0, now)
		k.mu.Lock()
		if e := k.idle[host]; e != nil && !e.recorded {
			delete(k.idle, host)
		}
		k.mu.Unlock()
	}
}

func (k *hostLoads) idleFailed(ctx context.Context, hosts []string, err error) {
	for _, host := range hosts {
		k.d.Log.ErrorContext(ctx, "fanind: the idle watch of a host is not moved; it keeps its last state", "host", host,
			"err", err)
	}
}

// idleHost is what the idle rule reads of host: its places, whether it takes a start and its waiting work by project.
func (k *hostLoads) idleHost(ctx context.Context, cfg config.Config, d idleDeps, host string,
	queues map[string]model.ProjectQueue, slots int) (hostload.IdleHost, error) {
	open := true
	if host != config.HostLocal {
		var h model.HostHealth
		var ok bool
		if d.Health != nil {
			h, ok = d.Health(host)
		}
		open = ok && h.Up()
	}
	if open && cfg.Placement.Watches() {
		open = k.State(host).State == model.HostLoadRoom
	}
	in := hostload.IdleHost{MaxWorkers: cfg.MaxWorkersOn(host), Slots: slots, Open: open}
	for _, p := range cfg.ProjectsOn(host) {
		q, ok := queues[p.Name]
		if !ok {
			return in, fmt.Errorf("read the queue of project %s for host %s: %w", p.Name, host, errNoQueue)
		}
		tasks, err := k.waitingOn(ctx, cfg, d, p, q, host)
		if err != nil {
			return in, err
		}
		in.Projects = append(in.Projects, tasks)
	}
	return in, nil
}

// waitingOn are the queued tasks of p's queue q that may run on host.
func (k *hostLoads) waitingOn(ctx context.Context, cfg config.Config, d idleDeps, p config.Project,
	q model.ProjectQueue, host string) ([]hostload.IdleTask, error) {
	tasks := []hostload.IdleTask{}
	for _, e := range q.Entries {
		if e.Task.State != model.TaskQueued {
			continue
		}
		task, err := k.branchKept(ctx, p, e.Task)
		if err != nil {
			return nil, err
		}
		if d.Unfit != nil && d.Unfit(cfg, p, task, host).Kind != "" {
			continue
		}
		tasks = append(tasks, hostload.IdleTask{ID: e.Task.ID, Project: p.Name, Queued: e.Task.CreatedAt, Wait: e.Wait})
	}
	return tasks, nil
}

// branchKept is task kept on the host of the open worktree of the branch it continues, when p lists that host (LD-14).
func (k *hostLoads) branchKept(ctx context.Context, p config.Project, task model.Task) (model.Task, error) {
	if task.Host != "" || task.Branch == "" {
		return task, nil
	}
	host, err := k.d.Store.BranchHost(ctx, p.Name, task.Branch, task.ID)
	if err != nil {
		return task, fmt.Errorf("read the worktree host of task %s: %w", task.ID, err)
	}
	if slices.Contains(p.HostNames(), host) || len(p.HostNames()) == 0 && host == config.HostLocal {
		task.Host = host
	}
	return task, nil
}

// advance moves the idle watch of host by one good tick and writes the host_idle it calls for: when idle begins, when
// its key changes and when it ends. One that cannot be written is called for again on the next tick (LD-27, LD-29).
func (k *hostLoads) advance(ctx context.Context, host string, c hostload.IdleCause, ok bool, maxWorkers int,
	now time.Time) {
	k.mu.Lock()
	e := k.idleOf(host)
	e.cause, e.max = c, maxWorkers
	switch {
	case !ok:
		e.since = time.Time{}
	case e.since.IsZero():
		e.since = now
	}
	e.idle = ok && now.Sub(e.since) >= hostload.IdleAfter
	var ev model.Event
	switch {
	case e.idle && (!e.recorded || e.recKey != c.Key || !e.recSince.Equal(e.since)):
		ev = idleEvent(host, model.HostIdle, c, e.since)
		ev.Detail = hostload.IdleSentence(host, c, maxWorkers, now.Sub(e.since))
	case !e.idle && e.recorded:
		ev = idleEvent(host, model.HostBusy, hostload.IdleCause{Free: c.Free, Waiting: c.Waiting, Key: e.recKey}, e.recSince)
		ev.Detail = fmt.Sprintf(busyDetailFmt, host, c.Free, c.Waiting)
	}
	since, idle := e.since, e.idle
	k.mu.Unlock()
	if ev.Type == "" {
		return
	}
	if err := k.appendIdle(ctx, ev); err != nil {
		k.d.Log.ErrorContext(ctx, "fanind: a host_idle event is not written; it is tried again on the next tick",
			"host", host, "err", err)
		return
	}
	if idle && c.Key.Kind == model.WaitReady {
		k.d.Log.WarnContext(ctx, "fanind: a host is idle behind a queued task that nothing holds; the scheduler does not start it",
			"host", host, "task_id", c.First.ID, "project", c.First.Project)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	e.recorded, e.recKey, e.recSince = idle, c.Key, since
}

// idleOf is the idle watch of host, made on first use. The caller holds the lock.
func (k *hostLoads) idleOf(host string) *idleEntry {
	if k.idle == nil {
		k.idle = map[string]*idleEntry{}
	}
	e, ok := k.idle[host]
	if !ok {
		e = &idleEntry{}
		k.idle[host] = e
	}
	return e
}

func (k *hostLoads) appendIdle(ctx context.Context, ev model.Event) error {
	err := k.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		return fmt.Errorf("record the idle state of host %s: %w", ev.Attrs[model.AttrHost], err)
	}
	return nil
}

// idleEvent is the host_idle of host in state with the numbers and key of c, since the stretch began.
func idleEvent(host string, state model.HostIdleState, c hostload.IdleCause, since time.Time) model.Event {
	attrs := model.Attrs{model.AttrHost: host, model.AttrHostIdleState: string(state),
		model.AttrFree: strconv.Itoa(c.Free), model.AttrWaiting: strconv.Itoa(c.Waiting),
		model.AttrKind: string(c.Key.Kind), model.AttrIdleSince: since.UTC().Format(time.RFC3339)}
	if c.Key.Root != "" {
		attrs[model.AttrIdleTask] = string(c.Key.Root)
	}
	return model.Event{Type: model.EventHostIdle, Attrs: attrs}
}

// Idle is the idle block of host for the snapshot; false while it is not idle with work waiting (SCENARIOS LD-22).
func (k *hostLoads) Idle(host string) (wire.HostIdle, bool) {
	now := k.d.Clock.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	e, ok := k.idle[host]
	if !ok || !e.idle {
		return wire.HostIdle{}, false
	}
	c := e.cause
	return wire.HostIdle{Since: e.since, Free: c.Free, Waiting: c.Waiting, Kind: string(c.Key.Kind),
		Task: string(c.Key.Root), Project: cmp.Or(c.Wait().RootProject, c.First.Project),
		Sentence: hostload.IdleSentence(host, c, e.max, now.Sub(e.since))}, true
}

// idlePlaces are the free places of each idle host. The caller holds the lock.
func (k *hostLoads) idlePlaces() map[string]int {
	out := map[string]int{}
	for host, e := range k.idle {
		if e.idle {
			out[host] = e.cause.Free
		}
	}
	return out
}

// watchedIdle turns the idle watch of k on with the queues of s, when there is one, and is k's idle block for the API.
func watchedIdle(k *hostLoads, s *sched.Scheduler, checks *hostChecks,
	health func(string) (model.HostHealth, bool), drains *drain.State) func(string) (wire.HostIdle, bool) {
	if k != nil && s != nil {
		k.watchIdle(idleDepsOf(s.Queues, k, checks, health, drains))
	}
	return hostIdleOf(k)
}

// hostIdleOf is the keeper's idle block for the API, nil without a keeper.
func hostIdleOf(k *hostLoads) func(string) (wire.HostIdle, bool) {
	if k == nil {
		return nil
	}
	return k.Idle
}

// metricHosts are the hosts of the keeper and of the idle watch, sorted. The caller holds the lock.
func (k *hostLoads) metricHosts() []string {
	names := slices.AppendSeq(slices.Collect(maps.Keys(k.hosts)), maps.Keys(k.idle))
	slices.Sort(names)
	return slices.Compact(names)
}
