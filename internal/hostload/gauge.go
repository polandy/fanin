package hostload

import (
	"fmt"
	"slices"
	"time"
)

const gib = 1 << 30

// The limits of the judge; their reasons are in spec placement.md, The rule.
const (
	// LoadFullAt and LoadRoomAt are load per core.
	LoadFullAt = 1.0
	LoadRoomAt = 0.7
	// Below a *Full* limit the host is full, above both *Room* limits it has room again.
	MemoryFullBytes   = 4 * gib
	MemoryFullPercent = 10
	MemoryRoomBytes   = 6 * gib
	MemoryRoomPercent = 15
	// MemoryHardPercent is where the soft memory limit becomes hard.
	MemoryHardPercent = 5
	DiskFullBytes     = 10 * gib
	DiskFullPercent   = 5
	DiskRoomBytes     = 15 * gib
	DiskRoomPercent   = 8
	// SwapFullRate is in bytes per second; room needs a rate of SwapRoomRate.
	SwapFullRate = 1 << 20
	SwapRoomRate = 0
	// ChargeCores and ChargeBytes are what one unsettled start is charged.
	ChargeCores = 2
	ChargeBytes = 4 * gib
)

// LimitKind is which starts a limit holds.
type LimitKind string

// The limit kinds: LimitHard holds every start, LimitSoft only ordinary ones.
const (
	LimitHard LimitKind = "hard"
	LimitSoft LimitKind = "soft"
)

// Unit is the unit of a verdict's value and limit.
type Unit string

// The units; a UnitPressure value is a PressureLevel.
const (
	UnitWorkers  Unit = "workers"
	UnitPerCore  Unit = "per_core"
	UnitBytes    Unit = "bytes"
	UnitPercent  Unit = "percent"
	UnitRate     Unit = "bytes_per_second"
	UnitSeconds  Unit = "seconds"
	UnitPressure Unit = "pressure"
)

// PressureLevel is a Pressure as a number, for a verdict of UnitPressure.
const (
	PressureLevelNormal   = 0
	PressureLevelWarn     = 1
	PressureLevelCritical = 2
)

var pressureLevels = map[Pressure]float64{PressureNormal: PressureLevelNormal, PressureWarn: PressureLevelWarn,
	PressureCritical: PressureLevelCritical}

// osDarwin is the Reading.OS that must carry a memory pressure.
const osDarwin = "darwin"

// gauge is one value against its two limits.
type gauge struct {
	unit                  Unit
	path                  string
	value, fullAt, roomAt float64
	// full is over the upper limit, clear is under the lower one; between them both are false.
	full, clear bool
	kind        LimitKind
}

// atLeast is a gauge that is full below fullAt and clear above roomAt.
func atLeast(unit Unit, kind LimitKind, value, fullAt, roomAt float64) gauge {
	return gauge{unit: unit, kind: kind, value: value, fullAt: fullAt, roomAt: roomAt,
		full: value < fullAt, clear: value > roomAt}
}

// limit is the one that binds: the upper limit when the value is over it, else the one to get under.
func (g gauge) limit() float64 {
	if g.full {
		return g.fullAt
	}
	return g.roomAt
}

// combine makes one gauge of a measure's gauges: the tightest one speaks, and it is clear only when all are.
func combine(gs []gauge) gauge {
	if len(gs) == 0 {
		return gauge{}
	}
	rank := func(g gauge) int {
		switch {
		case g.full && g.kind == LimitHard:
			return 0
		case g.full:
			return 1
		case !g.clear:
			return 2
		}
		return 3
	}
	// MinFunc keeps the first of equals.
	return slices.MinFunc(gs, func(a, b gauge) int { return rank(a) - rank(b) })
}

// loadGauge is the load per core with n starts charged; missing says why there is none.
func loadGauge(r Reading, n int) (g gauge, missing string) {
	switch {
	case r.Cores == nil:
		return gauge{}, "the reading has no cores"
	case *r.Cores < 1:
		return gauge{}, fmt.Sprintf("the reading has cores %d", *r.Cores)
	case r.Load1 == nil:
		return gauge{}, "the reading has no load1"
	}
	v := (*r.Load1 + ChargeCores*float64(n)) / float64(*r.Cores)
	return gauge{unit: UnitPerCore, kind: LimitSoft, value: v, fullAt: LoadFullAt, roomAt: LoadRoomAt,
		full: v >= LoadFullAt, clear: v <= LoadRoomAt}, ""
}

// memoryGauge is the available memory with n starts charged, and the pressure. When one of them is missing, g still
// judges the other.
func memoryGauge(r Reading, n int) (g gauge, missing string) {
	var gs []gauge
	switch {
	case r.MemoryAvailable == nil:
		missing = "the reading has no memory_available"
	case r.MemoryTotal == nil || *r.MemoryTotal == 0:
		missing = "the reading has no memory_total"
	default:
		left := max(float64(*r.MemoryAvailable)-ChargeBytes*float64(n), 0)
		percent := atLeast(UnitPercent, LimitSoft, percentOf(left, *r.MemoryTotal), MemoryFullPercent, MemoryRoomPercent)
		if percent.value < MemoryHardPercent {
			percent.kind, percent.fullAt = LimitHard, MemoryHardPercent
		}
		gs = append(gs, atLeast(UnitBytes, LimitSoft, left, MemoryFullBytes, MemoryRoomBytes), percent)
	}
	if r.MemoryPressure == nil {
		if r.OS == osDarwin {
			missing = "the reading has no memory_pressure"
		}
		return combine(gs), missing
	}
	p, known := pressureLevels[*r.MemoryPressure]
	if !known {
		return combine(gs), fmt.Sprintf("the reading has memory_pressure %q", *r.MemoryPressure)
	}
	return combine(append(gs, pressureGauge(p))), missing
}

func pressureGauge(level float64) gauge {
	g := gauge{unit: UnitPressure, kind: LimitSoft, value: level, fullAt: PressureLevelWarn,
		roomAt: PressureLevelNormal, full: level >= PressureLevelWarn, clear: level == PressureLevelNormal}
	if level == PressureLevelCritical {
		g.kind, g.fullAt = LimitHard, PressureLevelCritical
	}
	return g
}

// diskGauge is the tightest of the filesystems of paths. When a path is missing, g still judges the others.
func diskGauge(r Reading, paths []string) (g gauge, missing string) {
	if len(paths) == 0 {
		// Without a path there is nothing that could fill up.
		return gauge{unit: UnitBytes, kind: LimitHard, clear: true}, ""
	}
	var gs []gauge
	for _, p := range paths {
		i := slices.IndexFunc(r.Disks, func(d Disk) bool { return d.Path == p })
		if i < 0 || r.Disks[i].Total == 0 {
			missing = "the reading has no disk " + p
			continue
		}
		free, total := r.Disks[i].Free, r.Disks[i].Total
		bytes := atLeast(UnitBytes, LimitHard, float64(free), DiskFullBytes, DiskRoomBytes)
		percent := atLeast(UnitPercent, LimitHard, percentOf(float64(free), total), DiskFullPercent, DiskRoomPercent)
		bytes.path, percent.path = p, p
		gs = append(gs, bytes, percent)
	}
	return combine(gs), missing
}

// swapGauge is the rate at which the swap_out counter grew from was to is.
func swapGauge(was, is uint64, elapsed time.Duration) (g gauge, missing string) {
	if is < was {
		return gauge{}, fmt.Sprintf("the swap_out counter went backwards, from %d to %d", was, is)
	}
	v := float64(is-was) / elapsed.Seconds()
	return gauge{unit: UnitRate, kind: LimitSoft, value: v, fullAt: SwapFullRate, roomAt: SwapRoomRate,
		full: v > SwapFullRate, clear: v <= SwapRoomRate}, ""
}

func percentOf(part float64, total uint64) float64 { return 100 * part / float64(total) }
