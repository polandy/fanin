package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/pathglob"
)

// Lane is one lane of a serial_parallel lanes project: a task whose code paths its Paths cover belongs to it; the one
// lane without paths is the default lane, which takes every other task (SCENARIOS CH-64, CH-65).
type Lane struct {
	Name  string   `yaml:"name"`
	Paths []string `yaml:"paths"`
}

// SharedLanePaths are the paths every lane may touch; lane derivation ignores them (SCENARIOS CH-65).
var SharedLanePaths = []string{"docs/**", "cmd/**/testdata/**", "quality/**"}

// LanesOn reports whether p runs one task per lane: serial with serial_parallel lanes and lanes set (CH-64).
func (p Project) LanesOn() bool {
	return p.Serial && p.SerialParallel == SerialParallelLanes && len(p.Lanes) > 0
}

// LaneNames returns the names of p's lanes in config order.
func (p Project) LaneNames() []string {
	out := make([]string, len(p.Lanes))
	for i, l := range p.Lanes {
		out[i] = l.Name
	}
	return out
}

// DefaultLane returns the name of p's lane without paths; empty without lanes.
func (p Project) DefaultLane() string {
	for _, l := range p.Lanes {
		if len(l.Paths) == 0 {
			return l.Name
		}
	}
	return ""
}

// LaneFor derives the lane of a task with allowed_paths allowed: the first lane whose paths cover every code path
// (allowed minus SharedLanePaths), else the default lane; a task without code paths falls into the default lane
// (SCENARIOS CH-65). Empty when p runs no lanes.
func (p Project) LaneFor(allowed []string) string {
	if !p.LanesOn() {
		return ""
	}
	code := slices.DeleteFunc(slices.Clone(allowed), func(a string) bool { return coveredBy(SharedLanePaths, a) })
	if len(code) == 0 {
		return p.DefaultLane()
	}
	for _, l := range p.Lanes {
		if len(l.Paths) > 0 && !slices.ContainsFunc(code, func(a string) bool { return !coveredBy(l.Paths, a) }) {
			return l.Name
		}
	}
	return p.DefaultLane()
}

// CheckLane returns nil when name is a lane of p, else an error naming the lanes or saying p runs none.
func (p Project) CheckLane(name string) error {
	if !p.LanesOn() {
		return fmt.Errorf("project %s runs no lanes; set serial: true, serial_parallel: %s and lanes in its config, "+
			"or drop the lane", p.Name, SerialParallelLanes)
	}
	if !slices.Contains(p.LaneNames(), name) {
		return fmt.Errorf("lane %q is no lane of project %s; use one of %s", name, p.Name,
			strings.Join(p.LaneNames(), ", "))
	}
	return nil
}

// coveredBy reports whether some pattern of pats covers every file glob may name.
func coveredBy(pats []string, glob string) bool {
	return slices.ContainsFunc(pats, func(pat string) bool { return pathglob.Covers(pat, glob) })
}

// checkLanes checks the lanes of a project: only with serial and serial_parallel lanes, at least two, distinct
// names, valid paths, exactly one default lane, max_parallel equal to their count and max_active_prs at least it
// (SCENARIOS CH-67).
func checkLanes(path string, p Project) error {
	on := p.SerialParallel == SerialParallelLanes
	switch {
	case len(p.Lanes) > 0 && !on:
		return refErr(path, "/lanes", fmt.Sprint(len(p.Lanes)), ruleLanes, "set without serial_parallel: "+SerialParallelLanes,
			"set serial_parallel: "+SerialParallelLanes+" or drop lanes")
	case !on:
		return nil
	case !p.Serial:
		return refErr(path, "/serial_parallel", p.SerialParallel, ruleLanes, "set without serial: true",
			"set serial: true or drop serial_parallel")
	case len(p.Lanes) < minLanes:
		return refErr(path, "/lanes", fmt.Sprint(len(p.Lanes)), ruleLanes, fmt.Sprintf("fewer than %d lanes", minLanes),
			"list a lane with paths and a default lane without paths")
	}
	seen := map[string]bool{}
	defaults := 0
	for i, l := range p.Lanes {
		if seen[l.Name] {
			return refErr(path, pointer("/lanes", fmt.Sprint(i), "name"), l.Name, ruleLanes, "listed twice",
				"give each lane its own name")
		}
		seen[l.Name] = true
		if len(l.Paths) == 0 {
			defaults++
		}
		if err := pathglob.Validate(l.Paths); err != nil {
			return refErr(path, pointer("/lanes", fmt.Sprint(i), "paths"), strings.Join(l.Paths, ","), ruleLanes,
				err.Error(), "fix the path")
		}
	}
	if defaults != 1 {
		return refErr(path, "/lanes", fmt.Sprint(defaults), ruleLanes, "has not exactly one lane without paths",
			"leave the paths off one lane, the default lane, and give the others paths")
	}
	if p.MaxParallel != len(p.Lanes) {
		return refErr(path, "/max_parallel", fmt.Sprint(p.MaxParallel), ruleLanes,
			fmt.Sprintf("not the lane count %d", len(p.Lanes)), fmt.Sprintf("set max_parallel: %d", len(p.Lanes)))
	}
	if p.MaxActivePRs < len(p.Lanes) {
		return refErr(path, "/max_active_prs", fmt.Sprint(p.MaxActivePRs), ruleLanes,
			fmt.Sprintf("below the lane count %d", len(p.Lanes)), fmt.Sprintf("set max_active_prs: %d or more", len(p.Lanes)))
	}
	return nil
}

// minLanes is the fewest lanes serial_parallel lanes takes: one with paths and the default lane.
const minLanes = 2
