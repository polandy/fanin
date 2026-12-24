package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// reasonNoLoad is why a host whose fanin build sends no usable load is unknown.
const reasonNoLoad = "no load reading"

// hostLoadDeps are the keeper's seams.
type hostLoadDeps struct {
	Config config.Source
	Store  *store.Store
	Clock  clock.Clock
	// Reader reads the host fanind runs on.
	Reader hostload.Reader
	Log    *slog.Logger
}

// hostLoads keeps the load of every worker host in memory and judges the starts there (docs/dev/spec/placement.md, The
// keeper). It never calls the store under its lock.
type hostLoads struct {
	d hostLoadDeps
	// disks are the paths each remote host is probed for; a reload does not change them.
	disks map[string][]string
	wake  chan struct{}
	// stepped is told of every finished step of the loop; tests use it.
	stepped func()

	mu    sync.Mutex
	hosts map[string]*hostEntry
	// asked is the last answer, until its start is booked.
	asked *askedStart
	// pending are the would-hold events the loop has not written yet, oldest first.
	pending []model.Event
}

// hostEntry is one host.
type hostEntry struct {
	state hostload.State
	// last is the newest reading, taken at lastAt.
	last   *hostload.Reading
	lastAt time.Time
	// noLoad is set while the host answers without a usable load.
	noLoad   bool
	os, arch string
	// recorded is the state the last host_load event told.
	recorded  model.HostLoadState
	starts    []hostload.Start
	workers   int
	wouldHold int64
}

// askedStart is an answer whose start may follow.
type askedStart struct {
	task   model.TaskID
	host   string
	passes bool
	// held is the event of a start that would be held, without its run; nil when it would not.
	held *model.Event
}

// newHostLoads is the keeper of this host and every probed one. Each is unknown until its first reading; the runs
// younger than the settling time are charged again (SCENARIOS LD-10).
func newHostLoads(ctx context.Context, d hostLoadDeps) (*hostLoads, error) {
	cfg := d.Config.Current()
	k := &hostLoads{d: d, disks: map[string][]string{}, wake: make(chan struct{}, 1), stepped: func() {},
		hosts: map[string]*hostEntry{}}
	k.entry(config.HostLocal).os, k.entry(config.HostLocal).arch = goruntime.GOOS, goruntime.GOARCH
	for _, h := range healthHosts(cfg) {
		k.disks[h.Name] = h.Disks
		k.entry(h.Name)
	}
	since := d.Clock.Now().Add(-hostload.SettleTime)
	runs, err := d.Store.HostRuns(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("fanind: read the starts of the last %s: %w", hostload.SettleTime, err)
	}
	for _, r := range runs {
		e := k.entry(hostOfRun(cfg, r))
		if r.Live {
			e.workers++
		}
		if r.StartedAt.After(since) {
			e.starts = append(e.starts, hostload.Start{At: r.StartedAt, Passed: r.Priority})
		}
	}
	if cfg.Placement.Load == config.PlacementEnforce {
		d.Log.WarnContext(ctx, "fanind: the config has a key that does not do what it says yet", "warning", config.EnforceObserves)
	}
	return k, nil
}

// hostOfRun is the host r counts on: its own, else that of its project.
func hostOfRun(cfg config.Config, r store.HostRun) string {
	p, _ := cfg.Project(r.Project)
	return cmp.Or(r.Host, p.Host, config.HostLocal)
}

// entry is the entry of host, made on first use. The caller holds the lock or is the constructor.
func (k *hostLoads) entry(host string) *hostEntry {
	e, ok := k.hosts[host]
	if !ok {
		e = &hostEntry{recorded: model.HostLoadUnknown}
		k.hosts[host] = e
	}
	return e
}

// load is all the judge needs of host.
func (k *hostLoads) load(cfg config.Config, host string, e *hostEntry) hostload.Load {
	disks := k.disks[host]
	if host == config.HostLocal {
		disks = hostDisks(cfg, host)
	}
	return hostload.Load{State: e.state, Disks: disks, Workers: e.workers, MaxWorkers: cfg.MaxWorkersOn(host), Starts: e.starts}
}

// judged is load as a verdict sees it: a host that sends no load has no reading, whatever it sent before.
func (k *hostLoads) judged(cfg config.Config, host string, e *hostEntry) hostload.Load {
	l := k.load(cfg, host, e)
	if e.noLoad {
		l.State = hostload.State{}
	}
	return l
}

// explain names the missing load as the reason of an unknown verdict.
func (e *hostEntry) explain(v hostload.Verdict) hostload.Verdict {
	if e.noLoad && v.Measure == model.HostMeasureReading {
		v.Reason = reasonNoLoad
	}
	return v
}

// liveWorkers counts the live workers of every project by host.
func (k *hostLoads) liveWorkers(ctx context.Context, cfg config.Config) (map[string]int, error) {
	runs, err := k.d.Store.HostRuns(ctx, k.d.Clock.Now())
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, r := range runs {
		if r.Live {
			out[hostOfRun(cfg, r)]++
		}
	}
	return out, nil
}

// Loaded takes what a probe of host gave: its load, nil without a usable one, and whether the host answered. A host
// that does not answer keeps its last reading until that is stale. A change of state appends one host_load event; one
// that cannot be written is tried again after the next reading.
func (k *hostLoads) Loaded(ctx context.Context, host string, r *hostload.Reading, answered bool) {
	cfg := k.d.Config.Current()
	workers, err := k.liveWorkers(ctx, cfg)
	was, v := k.observe(cfg, host, r, answered, workers)
	if err != nil {
		k.d.Log.ErrorContext(ctx, "fanind: the live workers of a host are not counted; its state is not recorded",
			"host", host, "err", err)
		return
	}
	if !cfg.Placement.Watches() || was == v.State || len(cfg.ProjectsOn(host)) == 0 {
		return
	}
	ev := loadEvent(host, was, v)
	ev.Detail = fmt.Sprintf("%s: %s -> %s: %s", host, was, v.State, why(v))
	if err := k.append(ctx, ev); err != nil {
		k.d.Log.ErrorContext(ctx, "fanind: a host_load event is not written; it is tried again after the next reading",
			"host", host, "err", err)
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.entry(host).recorded = v.State
}

// observe takes a reading into the entry of host and returns the state recorded last and the verdict now. workers is
// nil when they could not be counted.
func (k *hostLoads) observe(cfg config.Config, host string, r *hostload.Reading, answered bool,
	workers map[string]int) (model.HostLoadState, hostload.Verdict) {
	now := k.d.Clock.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	e := k.entry(host)
	if workers != nil {
		e.workers = workers[host]
	}
	if answered {
		e.noLoad = r == nil
	}
	if r != nil {
		e.last, e.lastAt, e.os, e.arch = r, now, r.OS, r.Arch
		e.state = k.load(cfg, host, e).Observe(*r, now)
	}
	return e.recorded, e.explain(k.judged(cfg, host, e).Judge(now))
}

// Watch judges a start of task on at.Host (sched.LoadWatch). With placement.load off it reads nothing. No start is held
// yet: one the judge does not admit is marked and goes ahead.
func (k *hostLoads) Watch(ctx context.Context, task model.Task, p config.Project, class hostload.Class,
	at sched.Placement) (sched.Placement, error) {
	cfg := k.d.Config.Current()
	if !cfg.Placement.Watches() {
		k.ask(nil)
		return at, nil
	}
	workers, err := k.liveWorkers(ctx, cfg)
	if err != nil {
		k.ask(&askedStart{task: task.ID, host: at.Host, passes: class == hostload.ClassPriority})
		return at, fmt.Errorf("judge the load of host %s: %w", at.Host, err)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	e := k.entry(at.Host)
	e.workers = workers[at.Host]
	answer := k.judged(cfg, at.Host, e).Admit(class, k.d.Clock.Now())
	v := e.explain(answer.Verdict)
	k.asked = &askedStart{task: task.ID, host: at.Host, passes: answer.Passes}
	if answer.Start {
		return at, nil
	}
	ev := loadEvent(at.Host, e.recorded, v)
	ev.Detail, ev.Project, ev.TaskID = model.DetailWouldHold, p.Name, task.ID
	k.asked.held = &ev
	at.WouldHold = true
	at.Candidates = markHeld(at.Candidates, at.Host, v)
	return at, nil
}

func (k *hostLoads) ask(a *askedStart) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked = a
}

// markHeld is a copy of candidates in which host has v as its reason.
func markHeld(candidates []sched.Candidate, host string, v hostload.Verdict) []sched.Candidate {
	kind := sched.PlaceFull
	if v.State == model.HostLoadUnknown {
		kind = sched.PlaceUnknown
	}
	held := sched.Candidate{Host: host, Reason: sched.PlaceReason{Kind: kind, Text: "host " + host + ": " + why(v), Verdict: v}}
	out := slices.Clone(candidates)
	if i := slices.IndexFunc(out, func(c sched.Candidate) bool { return c.Host == host }); i >= 0 {
		out[i] = held
		return out
	}
	return append(out, held)
}

// Started charges run to host (sched.LoadWatch). A start nobody asked for is a handover's: it takes the host's priority
// pass when it needs one, and is never counted as one that would be held.
func (k *hostLoads) Started(host string, run model.RunID, at time.Time) {
	cfg := k.d.Config.Current()
	k.mu.Lock()
	defer k.mu.Unlock()
	e, a := k.entry(host), k.asked
	k.asked = nil
	start := hostload.Start{At: at}
	switch {
	case a != nil && a.host == host && ownRun(a.task, run):
		start.Passed = a.passes
		if a.held != nil {
			a.held.RunID = run
			e.wouldHold++
			k.pending = append(k.pending, *a.held)
			k.wakeUp()
		}
	case cfg.Placement.Watches():
		start.Passed = k.judged(cfg, host, e).Admit(hostload.ClassPriority, at).Passes
	}
	e.workers++
	e.starts = append(slices.DeleteFunc(e.starts, func(s hostload.Start) bool { return at.Sub(s.At) >= hostload.SettleTime }), start)
}

// ownRun reports whether run is one of task.
func ownRun(task model.TaskID, run model.RunID) bool {
	n, err := strconv.Atoi(string(run[strings.LastIndex(string(run), "-")+1:]))
	return err == nil && sched.RunID(task, n) == run
}

func (k *hostLoads) wakeUp() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// State is what the judge says of host now, from memory.
func (k *hostLoads) State(host string) hostload.Verdict {
	cfg := k.d.Config.Current()
	k.mu.Lock()
	defer k.mu.Unlock()
	e := k.entry(host)
	return e.explain(k.judged(cfg, host, e).Judge(k.d.Clock.Now()))
}

// Platform is the GOOS and GOARCH of host, empty until its first reading; it is kept in every mode.
func (k *hostLoads) Platform(host string) (os, arch string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e := k.entry(host)
	return e.os, e.arch
}

// Metrics is the load of every host by name.
func (k *hostLoads) Metrics() []metrics.HostLoad {
	cfg, now := k.d.Config.Current(), k.d.Clock.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]metrics.HostLoad, 0, len(k.hosts))
	for _, host := range slices.Sorted(maps.Keys(k.hosts)) {
		e := k.hosts[host]
		m := metrics.HostLoad{Host: host, WouldHold: e.wouldHold,
			Full: k.judged(cfg, host, e).Judge(now).State == model.HostLoadFull}
		if e.last != nil && !e.noLoad && now.Sub(e.lastAt) <= hostload.StaleAfter {
			m.MemoryAvailable = e.last.MemoryAvailable
			if e.last.Load1 != nil && e.last.Cores != nil && *e.last.Cores > 0 {
				perCore := *e.last.Load1 / float64(*e.last.Cores)
				m.LoadPerCore = &perCore
			}
		}
		out = append(out, m)
	}
	return out
}

// run reads this host at once and on every tick, and writes the would-hold events when one is waiting.
func (k *hostLoads) run(ctx context.Context) {
	tick := k.d.Clock.After(hostload.ProbeInterval)
	k.step(ctx)
	for {
		k.stepped()
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
			k.flush(ctx)
		case <-tick:
			tick = k.d.Clock.After(hostload.ProbeInterval)
			k.step(ctx)
		}
	}
}

// step reads this host and writes what is pending.
func (k *hostLoads) step(ctx context.Context) {
	r := k.d.Reader.Read(ctx, hostDisks(k.d.Config.Current(), config.HostLocal))
	if ctx.Err() != nil {
		return
	}
	k.Loaded(ctx, config.HostLocal, &r, true)
	k.flush(ctx)
}

// flush writes the pending events in order; the first that fails stays for the next tick. Only the loop calls it.
func (k *hostLoads) flush(ctx context.Context) {
	for {
		k.mu.Lock()
		if len(k.pending) == 0 {
			k.mu.Unlock()
			return
		}
		ev := k.pending[0]
		k.mu.Unlock()
		if err := k.append(ctx, ev); err != nil {
			k.d.Log.ErrorContext(ctx, "fanind: a would-hold event is not written; it is tried again on the next tick",
				"host", ev.Attrs[model.AttrHost], "project", ev.Project, "task_id", ev.TaskID, "run_id", ev.RunID, "err", err)
			return
		}
		k.mu.Lock()
		k.pending = k.pending[1:]
		k.mu.Unlock()
	}
}

func (k *hostLoads) append(ctx context.Context, ev model.Event) error {
	err := k.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		return fmt.Errorf("record the load of host %s: %w", ev.Attrs[model.AttrHost], err)
	}
	return nil
}

// loadEvent is the host_load event of verdict v on host, without its detail.
func loadEvent(host string, was model.HostLoadState, v hostload.Verdict) model.Event {
	attrs := model.Attrs{model.AttrHost: host, model.AttrLoadWas: string(was), model.AttrLoadState: string(v.State),
		model.AttrMeasure: string(v.Measure)}
	if v.Reason == "" {
		attrs[model.AttrValue], attrs[model.AttrLimit] = decimal(v.Value), decimal(v.Limit)
	}
	return model.Event{Type: model.EventHostLoad, Attrs: attrs}
}

// why is v for a person.
func why(v hostload.Verdict) string {
	if v.Reason != "" {
		return v.Reason
	}
	return fmt.Sprintf("%s %s, limit %s", v.Measure, decimal(v.Value), decimal(v.Limit))
}

func decimal(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// loadWatch is k for the scheduler, nil without a keeper.
func loadWatch(k *hostLoads) sched.LoadWatch {
	if k == nil {
		return nil
	}
	return k
}

// startHostLoads runs the keeper's loop; the returned func stops it and waits for its end.
func startHostLoads(ctx context.Context, l *loops, k *hostLoads) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := l.Go(ctx, loopHostLoad, k.run)
	return func() {
		cancel()
		<-done
	}
}
