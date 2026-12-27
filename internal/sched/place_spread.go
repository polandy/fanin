package sched

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

// PlaceWorkerKind is a remote host for a task whose worker kind runs on the control host only (RH-17).
const PlaceWorkerKind PlaceReasonKind = "worker_kind"

// PlaceVerifyMaintain is a remote host for the maintain task of a verify skill, which runs where the verify run does (VF-62).
const PlaceVerifyMaintain PlaceReasonKind = "verify_maintain"

// spread is the placement fanind uses (docs/dev/spec/placement.md, The choice): a new task goes to the allowed host with
// the lowest charged load, and without a load reading to the one with the fewest live workers for its size. The scheduler
// uses it when no Placer is wired.
type spread struct{ s *Scheduler }

func (sp spread) Place(ctx context.Context, task model.Task, p config.Project, class hostload.Class) (Placement, error) {
	names := hostNames(p)
	if len(names) == 1 {
		host := cmp.Or(task.Host, names[0])
		return oneHost(host, sp.unfit(p, task, host)), nil
	}
	if task.Host != "" {
		return keptPlacement(names, task.Host, sp.unfit(p, task, task.Host)), nil
	}
	at := Placement{Candidates: make([]Candidate, 0, len(names))}
	var allowed []string
	home := sp.homeMirror(p, names[0])
	for _, name := range names {
		why := sp.refused(p, task, name)
		if why.Kind == "" && name != names[0] {
			why = home
		}
		if why.Kind == "" {
			allowed = append(allowed, name)
		}
		at.Candidates = append(at.Candidates, Candidate{Host: name, Reason: why})
	}
	if len(allowed) == 0 {
		return at, nil
	}
	best, err := sp.choose(ctx, allowed, class)
	if err != nil {
		return Placement{}, err
	}
	at.Host = best.Host
	for i, c := range at.Candidates {
		if c.Reason.Kind == "" && c.Host != at.Host {
			at.Candidates[i].Reason = best.Others[c.Host]
		}
	}
	return at, nil
}

// unfit is Deps.unfit for the next run of task, whose kind may pin it to the host of its endpoint.
func (sp spread) unfit(p config.Project, task model.Task, host string) PlaceReason {
	kind, _ := sp.s.fallbackOf(task.ID, cmp.Or(task.WorkerKind, p.WorkerKind))
	if why := sp.s.d.offEndpoint(p, kind, host); why.Kind != "" {
		return why
	}
	return sp.s.d.unfit(p, task, host)
}

// choose is which of the allowed hosts takes a new task of class: by load where one is read, else by the live workers.
func (sp spread) choose(ctx context.Context, allowed []string, class hostload.Class) (LoadChoice, error) {
	picking, classes := map[string]int{}, map[string][]hostload.Class{}
	for _, id := range slices.Sorted(maps.Keys(sp.s.picking)) {
		if r := sp.s.picking[id]; r.host != "" {
			picking[r.host]++
			classes[r.host] = append(classes[r.host], r.class)
		}
	}
	if sp.s.d.Loads != nil {
		c, err := sp.s.d.Loads.Choose(ctx, allowed, classes, class)
		if err != nil || c.Host != "" {
			return c, err
		}
	}
	live, err := sp.live(ctx, picking)
	if err != nil {
		return LoadChoice{}, err
	}
	c := LoadChoice{Host: leastLoaded(allowed, live, sp.s.d.HostCores), Others: map[string]PlaceReason{}}
	for _, name := range allowed {
		if name != c.Host {
			c.Others[name] = PlaceReason{Kind: PlaceNotBest,
				Text: fmt.Sprintf("%s has %d live, %s has %d", name, live[name], c.Host, live[c.Host])}
		}
	}
	return c, nil
}

func (spread) Started(string, model.RunID, time.Time) {}

// oneHost answers for the one host a task may go to, which why, unless it is zero, speaks against.
func oneHost(host string, why PlaceReason) Placement {
	at := Placement{Host: host, Candidates: []Candidate{{Host: host, Reason: why}}}
	if why.Kind != "" {
		at.Host = ""
	}
	return at
}

// keptPlacement is oneHost for a task that stays on kept: every other host of names is refused for it.
func keptPlacement(names []string, kept string, why PlaceReason) Placement {
	at := oneHost(kept, why)
	if slices.Contains(names, kept) {
		at.Candidates = nil
	}
	for _, name := range names {
		c := Candidate{Host: name, Reason: why}
		if name != kept {
			c.Reason = PlaceReason{Kind: PlaceKept, Text: kept}
		}
		at.Candidates = append(at.Candidates, c)
	}
	return at
}

// refused is why a new task of p cannot start on host now; the zero reason when it can. What no wait changes comes
// first. A host whose health, mirror or host_check cannot be told is refused: no start is a guess.
func (sp spread) refused(p config.Project, task model.Task, host string) PlaceReason {
	d := &sp.s.d
	kind, _ := sp.s.fallbackOf(task.ID, cmp.Or(task.WorkerKind, p.WorkerKind))
	if why := d.offEndpoint(p, kind, host); why.Kind != "" {
		return why
	}
	if host == config.HostLocal {
		return d.unfit(p, task, host)
	}
	if kind == intake.KindOpencode {
		return PlaceReason{Kind: PlaceWorkerKind,
			Text: fmt.Sprintf("host %s runs no %s worker", host, intake.KindOpencode)}
	}
	if p.VerifyRun != nil && isMaintain(task) {
		return PlaceReason{Kind: PlaceVerifyMaintain,
			Text: fmt.Sprintf("host %s: a %s task runs on the control host", host, model.LabelVerifyMaintain)}
	}
	if why := d.lacksLabel(p, task, host); why.Kind != "" {
		return why
	}
	if h, down := d.hostDown(host); down {
		return notUp(host, h.State)
	}
	if d.HostMirror != nil {
		if err := d.HostMirror(p, host); err != nil {
			return PlaceReason{Kind: PlaceNoMirror, Text: fmt.Sprintf("host %s: %v", host, err)}
		}
	}
	return d.unfit(p, task, host)
}

// homeMirror is why no host of p takes a new task while the mirror of its first host is missing: fanind reads the
// project through it (forge, review, picker), wherever the task runs. The zero reason with a mirror or a local home.
func (sp spread) homeMirror(p config.Project, home string) PlaceReason {
	if home == config.HostLocal || sp.s.d.HostMirror == nil {
		return PlaceReason{}
	}
	if err := sp.s.d.HostMirror(p, home); err != nil {
		return PlaceReason{Kind: PlaceNoMirror, Text: fmt.Sprintf("the project's first host %s: %v", home, err)}
	}
	return PlaceReason{}
}

// live counts the live workers of every scheduled project and the tasks in their pick by host: a task whose newest
// run has not ended is one worker on the host of that run.
func (sp spread) live(ctx context.Context, picking map[string]int) (map[string]int, error) {
	out := maps.Clone(picking)
	for _, p := range sp.s.projects {
		v, err := sp.s.view(ctx, p)
		if err != nil {
			return nil, fmt.Errorf("sched: count the live workers of project %s by host: %w", p.Name, err)
		}
		for _, t := range v.tasks {
			runs := v.runs[t.ID]
			if n := len(runs); n > 0 && !runs[n-1].State.Terminal() {
				out[cmp.Or(runs[n-1].Worker.Host, t.Host, hostName(p))]++
			}
		}
	}
	return out, nil
}

// leastLoaded is the host of hosts with the fewest live workers for its size, the first of them on a tie. The size is
// the host's cores; when cores does not know them for every host, the plain count decides.
func leastLoaded(hosts []string, live map[string]int, cores func(host string) (int, bool)) string {
	size := make(map[string]int, len(hosts))
	for _, h := range hosts {
		size[h] = 1
	}
	if cores != nil {
		known := make(map[string]int, len(hosts))
		for _, h := range hosts {
			if n, ok := cores(h); ok && n > 0 {
				known[h] = n
			}
		}
		if len(known) == len(size) {
			size = known
		}
	}
	best := hosts[0]
	for _, h := range hosts[1:] {
		if live[h]*size[best] < live[best]*size[h] { // live[h]/size[h] < live[best]/size[best]
			best = h
		}
	}
	return best
}

// placeWhy names why the hosts of at do not take the start, one reason per host, for the owner. The chosen host is left
// out: its reason is what its load would hold it for. So are the hosts a kept task may not move to.
func placeWhy(at Placement) string {
	var out []string
	for _, c := range at.Candidates {
		if c.Reason.Kind != "" && c.Reason.Kind != PlaceKept && c.Host != at.Host {
			out = append(out, cmp.Or(c.Reason.Text, fmt.Sprintf("host %s %s", c.Host, c.Reason.Kind)))
		}
	}
	return strings.Join(out, hostReasonSep)
}

// hostReasonSep joins the reasons of several hosts in one wait reason.
const hostReasonSep = "; "

// noHostUp is the admission reason of a project with several hosts none of which is up, one `host <name> <state>` per
// host; "" when one is up. One host down never holds the project (LD-12).
func (d *Deps) noHostUp(p config.Project) string {
	var out []string
	for _, name := range p.HostNames() {
		h, down := d.hostDown(name)
		if !down {
			return ""
		}
		out = append(out, model.HostReason(name, h.State))
	}
	return strings.Join(out, hostReasonSep)
}

// projectHold is why no new task of p can start on any of its hosts, "" when one is up.
func (d *Deps) projectHold(p config.Project) string {
	if len(p.HostNames()) > 1 {
		return d.noHostUp(p)
	}
	return d.hostHold(p)
}

// pickHost is the host a task about to be picked for is counted on until its run is written; ok is false when no
// host takes its start now. The answer does not bind: the spawn asks again.
// class is how that start meets the limits of the host.
func (s *Admission) pickHost(ctx context.Context, p config.Project, task model.Task) (host string, class hostload.Class,
	ok bool, err error) {
	if class, err = s.placeClass(ctx, task); err != nil {
		return "", "", false, err
	}
	kind, _ := s.host.fallbackOf(task.ID, cmp.Or(task.WorkerKind, p.WorkerKind))
	if len(p.HostNames()) < 2 && s.d.endpointHost(kind) == "" {
		at, err := s.d.startOn(ctx, p, task)
		return hostName(at), class, err == nil, err
	}
	at, err := s.place(ctx, p, task)
	return at.Host, class, err == nil && at.Host != "", err
}
