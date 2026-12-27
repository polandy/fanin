package sched

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

// HostCheckState is what is known of a project's host_check on a host; the zero value is unknown.
type HostCheckState string

// The host_check states. Only HostCheckPassed allows a start.
const (
	HostCheckUnknown HostCheckState = ""
	HostCheckPassed  HostCheckState = "pass"
	HostCheckFailed  HostCheckState = "fail"
)

// HostCheck is the last result of a project's host_check on a host; Detail is the first output line of a failed one, or
// why nothing is known.
type HostCheck struct {
	State  HostCheckState
	Detail string
}

// PlaceEndpoint is a host that does not serve the endpoint of the next run's kind (LD-33).
const PlaceEndpoint PlaceReasonKind = "endpoint_host"

// endpointHost is the one host a run of kind may start on; empty when the kind pins none.
func (d *Deps) endpointHost(kind string) string {
	if e := d.Config.WorkerKinds[kind].Endpoint; e != nil {
		return e.Host
	}
	return ""
}

// offEndpoint is why host takes no run of kind: its endpoint is on another one.
func (d *Deps) offEndpoint(p config.Project, kind, host string) PlaceReason {
	pinned := d.endpointHost(kind)
	if pinned == "" || pinned == host {
		return PlaceReason{}
	}
	text := fmt.Sprintf("host %s does not serve the endpoint of kind %s, host %s does", host, kind, pinned)
	if !slices.Contains(hostNames(p), pinned) {
		text += ", which project " + p.Name + " does not list"
	}
	return PlaceReason{Kind: PlaceEndpoint, Text: text}
}

// Unfit is why task of p may not run on host whatever waits: a kept host elsewhere, a worker kind the host runs not
// or whose endpoint is elsewhere, a label it lacks or a host_check that has not passed there; the zero reason when it
// may (SCENARIOS LD-26).
func (d *Deps) Unfit(p config.Project, task model.Task, host string) PlaceReason {
	if task.Host != "" && task.Host != host {
		return PlaceReason{Kind: PlaceKept, Text: task.Host}
	}
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	if host != config.HostLocal && kind == intake.KindOpencode {
		return PlaceReason{Kind: PlaceWorkerKind, Text: fmt.Sprintf("host %s runs no %s worker", host, kind)}
	}
	if why := d.offEndpoint(p, kind, host); why.Kind != "" {
		return why
	}
	return d.unfit(p, task, host)
}

// unfit is why host does not suit the tasks of p, whatever its health: a needed label it lacks, or a host_check that has
// not passed there. A kept host the project no longer lists runs no host_check for it.
func (d *Deps) unfit(p config.Project, task model.Task, host string) PlaceReason {
	if why := d.lacksLabel(p, task, host); why.Kind != "" {
		return why
	}
	if why := d.unmeasured(p, task, host); why.Kind != "" {
		return why
	}
	if p.HostCheck == "" || !slices.Contains(hostNames(p), host) {
		return PlaceReason{}
	}
	var c HostCheck
	if d.HostCheck != nil {
		c = d.HostCheck(p, host)
	}
	switch c.State {
	case HostCheckPassed:
		return PlaceReason{}
	case HostCheckFailed:
		return PlaceReason{Kind: PlaceCheckFailed, Text: fmt.Sprintf("host %s fails the host_check: %s", host, c.Detail)}
	}
	return PlaceReason{Kind: PlaceCheckUnknown, Text: fmt.Sprintf("host %s has no host_check result: %s", host,
		cmp.Or(c.Detail, "it has not run yet"))}
}

// lacksLabel names the needs of task that host is known not to have: a label nobody states for it, or another measured
// os or arch.
func (d *Deps) lacksLabel(p config.Project, task model.Task, host string) PlaceReason {
	stated, os, arch := d.Config.HostLabels(host), "", ""
	if d.HostPlatform != nil {
		os, arch = d.HostPlatform(host)
	}
	var missing []string
	for _, n := range p.TaskNeeds(task.Labels, nil) {
		has := slices.Contains(stated, n)
		if v, ok := strings.CutPrefix(n, config.LabelOS); ok {
			has = os == "" || os == v
		} else if v, ok := strings.CutPrefix(n, config.LabelArch); ok {
			has = arch == "" || arch == v
		}
		if !has {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return PlaceReason{}
	}
	return PlaceReason{Kind: PlaceLabel, Missing: missing,
		Text: fmt.Sprintf("host %s lacks %s", host, strings.Join(missing, ", "))}
}

// unmeasured names the os and arch needs of task on a host whose platform nobody has read yet.
func (d *Deps) unmeasured(p config.Project, task model.Task, host string) PlaceReason {
	var os, arch string
	if d.HostPlatform != nil {
		os, arch = d.HostPlatform(host)
	}
	var open []string
	for _, n := range p.TaskNeeds(task.Labels, nil) {
		if strings.HasPrefix(n, config.LabelOS) && os == "" || strings.HasPrefix(n, config.LabelArch) && arch == "" {
			open = append(open, n)
		}
	}
	if len(open) == 0 {
		return PlaceReason{}
	}
	return PlaceReason{Kind: PlaceLabel, Missing: open,
		Text: fmt.Sprintf("host %s has sent no reading that shows %s yet", host, strings.Join(open, ", "))}
}

func notUp(host string, state model.HostState) PlaceReason {
	return PlaceReason{Kind: PlaceNotUp, Text: model.HostReason(host, state), State: state}
}
