package main

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

// heldTask is a task a host holds, or in observe mode would hold.
type heldTask struct{ since, seen time.Time }

const (
	// reasonNoReading is the reason of a host the keeper has no entry for.
	reasonNoReading = "the host has given no reading yet"
	sentenceRoom    = "Has room"
	sentenceNoRead  = "No reading: "
	sentenceFullFmt = "Full: %s"
	mib             = 1 << 20
	gibBytes        = 1 << 30
)

// effectiveMode is the mode a view reads: no start is held yet, so enforce reads like observe (config.EnforceObserves).
const effectiveMode = string(config.PlacementObserve)

// Snapshot is the keeper's view of host for the snapshot; false while placement.load is off. A host the keeper has not
// seen is unknown, never an error.
func (k *hostLoads) Snapshot(host string) (wire.HostLoad, bool) {
	cfg, now := k.d.Config.Current(), k.d.Clock.Now()
	if !cfg.Placement.Watches() {
		return wire.HostLoad{}, false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, seen := k.hosts[host]; !seen {
		return wire.HostLoad{State: string(model.HostLoadUnknown), Mode: effectiveMode,
			Measure: string(model.HostMeasureReading), Sentence: sentenceNoRead + reasonNoReading, HeldTasks: []string{}}, true
	}
	e := k.entry(host)
	l := k.judged(cfg, host, e)
	v := e.explain(l.Judge(now))
	n := l.Numbers(now)
	out := wire.HostLoad{State: string(v.State), Mode: effectiveMode, Measure: string(v.Measure),
		Sentence: sentenceOf(v), LoadPerCore: numberOf(n.Load), MemoryAvailableBytes: numberOf(n.MemoryBytes),
		MemoryAvailablePct: numberOf(n.MemoryPercent), DiskFreeBytes: numberOf(n.DiskBytes),
		Workers: wire.LoadNumber{Value: n.Workers.Value, Limit: n.Workers.Limit}, Settling: n.Settling,
		HeldTasks: []string{}}
	if v.State == model.HostLoadRoom {
		out.Measure = ""
	}
	if n.Age != nil {
		age := math.Round(n.Age.Seconds())
		out.ReadingAgeSeconds = &age
	}
	for _, id := range slices.Sorted(maps.Keys(e.held)) {
		if v.State == model.HostLoadRoom {
			break
		}
		h := e.held[id]
		if now.Sub(h.seen) > hostload.SettleTime {
			delete(e.held, id)
			continue
		}
		out.HeldTasks = append(out.HeldTasks, string(id))
		if out.HeldSince == nil || h.since.Before(*out.HeldSince) {
			since := h.since
			out.HeldSince = &since
		}
	}
	return out, true
}

func numberOf(n *hostload.Number) *wire.LoadNumber {
	if n == nil {
		return nil
	}
	return &wire.LoadNumber{Value: n.Value, Limit: n.Limit}
}

// hold records that task is held on e at now; release that it is not.
func (e *hostEntry) hold(task model.TaskID, now time.Time) {
	if e.held == nil {
		e.held = map[model.TaskID]heldTask{}
	}
	h, ok := e.held[task]
	if !ok {
		h.since = now
	}
	h.seen = now
	e.held[task] = h
}

// sentenceOf says v in words, with the measure, its value and its limit.
func sentenceOf(v hostload.Verdict) string {
	switch v.State {
	case model.HostLoadRoom:
		return sentenceRoom
	case model.HostLoadFull:
		return fmt.Sprintf(sentenceFullFmt, measureText(v))
	}
	return sentenceNoRead + v.Reason
}

func measureText(v hostload.Verdict) string {
	name, value, limit := string(v.Measure), amount(v.Unit, v.Value), amount(v.Unit, v.Limit)
	switch {
	case v.Unit == hostload.UnitPerCore:
		return fmt.Sprintf("%s %s per core, limit %s", name, value, limit)
	case v.Measure == model.HostMeasureDisk && v.Path != "":
		return fmt.Sprintf("%s %s free on %s, limit %s", name, value, v.Path, limit)
	}
	return fmt.Sprintf("%s %s, limit %s", name, value, limit)
}

func amount(u hostload.Unit, v float64) string {
	switch u {
	case hostload.UnitPerCore:
		return fmt.Sprintf("%.1f", v)
	case hostload.UnitBytes:
		return fmt.Sprintf("%.1f GiB", v/gibBytes)
	case hostload.UnitRate:
		return fmt.Sprintf("%.1f MiB/s", v/mib)
	case hostload.UnitPercent:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + " %"
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0")
}
