package config

import (
	"fmt"
)

// TimingViolation is one timing relation the config breaks: both keys, their values and the fix.
type TimingViolation struct {
	// Project is the project whose keys clash; empty for a relation between daemon keys alone.
	Project string
	// Keys are the two keys of the relation; the unit's stop timeout is named TimeoutStopSec.
	Keys [2]string
	// Msg says what is wrong and Fix what to change.
	Msg, Fix string
}

// String is the one-line report of config validate.
func (v TimingViolation) String() string {
	where := ""
	if v.Project != "" {
		where = "project " + v.Project + ": "
	}
	return fmt.Sprintf("%s%s and %s: %s; fix: %s", where, v.Keys[0], v.Keys[1], v.Msg, v.Fix)
}

// keyTimeoutStop names the unit's TimeoutStopSec in a violation.
const keyTimeoutStop = "TimeoutStopSec"

// TimingViolations checks every relation of the spec's timing list (docs/dev/spec/config.md, Timing relations)
// and reports each one that is broken (SCENARIOS CH-43). A key at zero is off and breaks nothing.
func (c Config) TimingViolations() []TimingViolation {
	var out []TimingViolation
	if d := c.DrainTimeout.Std(); d >= StopTimeout {
		out = append(out, TimingViolation{Keys: [2]string{"drain_timeout", keyTimeoutStop},
			Msg: fmt.Sprintf("drain_timeout %s is not below the unit's TimeoutStopSec %s, so systemd kills fanind mid-drain", d, StopTimeout),
			Fix: "set a shorter drain_timeout, e.g. 40m"})
	}
	for _, p := range c.Projects {
		out = append(out, c.projectTiming(p)...)
	}
	return out
}

// projectTiming checks the relations of one project's keys and the daemon keys that bound them.
func (c Config) projectTiming(p Project) []TimingViolation {
	var out []TimingViolation
	add := func(a, b, msg, fix string) {
		out = append(out, TimingViolation{Project: p.Name, Keys: [2]string{a, b}, Msg: msg, Fix: fix})
	}
	stall, timeout, wall := p.StallAfter.Std(), p.WorkerTimeout.Std(), p.WorkerMaxWall.Std()
	if stall > 0 && timeout > 0 && stall >= timeout {
		add("stall_after", "worker_timeout", fmt.Sprintf("stall_after %s is not below worker_timeout %s, so a run ends before it is ever called stalled", stall, timeout),
			"set stall_after below worker_timeout or raise worker_timeout")
	}
	if timeout > 0 && wall > 0 && timeout > wall {
		add("worker_timeout", "worker_max_wall", fmt.Sprintf("worker_timeout %s is above worker_max_wall %s, so the run is handed over before the timeout can end it", timeout, wall),
			"set worker_timeout to at most worker_max_wall or raise worker_max_wall")
	}
	if loop := p.LoopStallAfter.Std(); loop > 0 && stall > 0 && loop < stall {
		add("loop_stall_after", "stall_after", fmt.Sprintf("loop_stall_after %s is below stall_after %s, so the watchdog asks the owner before a stalled run is even detected", loop, stall),
			"raise loop_stall_after to at least stall_after, or set it to 0s to turn the watchdog off")
	}
	if step, push := p.VerifyTimeout.Std(), p.PushVerifyTimeout.Std(); step > 0 && push > 0 && step > push {
		add("verify_timeout", "push_verify_timeout", fmt.Sprintf("a verify step may run %s but the push guard that runs all steps is killed after %s", step, push),
			"raise push_verify_timeout above the whole verify tier or lower verify_timeout")
	}
	if drain, review := c.DrainTimeout.Std(), p.ReviewTimeout.Std(); drain > 0 && review > 0 && drain < review {
		add("drain_timeout", "review_timeout", fmt.Sprintf("drain_timeout %s is below review_timeout %s, so a stop cuts a review that was still allowed to run", drain, review),
			"raise drain_timeout to at least review_timeout (below "+StopTimeout.String()+") or lower review_timeout")
	}
	return out
}
