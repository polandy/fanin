package hostload

import (
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/model"
)

const mib = 1 << 20

// pressureNames are the pressure levels in words.
var pressureNames = map[float64]Pressure{PressureLevelNormal: PressureNormal, PressureLevelWarn: PressureWarn,
	PressureLevelCritical: PressureCritical}

// Words is the measure of a full host for the owner, with its value and limit: "load 1.4 per core for 2 min, limit
// 1.0"; for an unknown host it is the reason.
func (v Verdict) Words() string {
	if v.Reason != "" {
		return v.Reason
	}
	value, limit := inUnit(v.Unit, v.Value), inUnit(v.Unit, v.Limit)
	switch v.Measure {
	case model.HostMeasureWorkers:
		return value + " of " + limit + " workers"
	case model.HostMeasureLoad:
		return "load " + value + " per core" + v.Lasted() + ", limit " + limit
	case model.HostMeasureMemory:
		if v.Unit != UnitPressure {
			return value + " memory left, limit " + limit
		}
		return "memory pressure " + value
	case model.HostMeasureDisk:
		if v.Path != "" {
			return value + " free on " + v.Path + ", limit " + limit
		}
		return value + " disk free, limit " + limit
	}
	return string(v.Measure) + " " + value + ", limit " + limit
}

func inUnit(u Unit, v float64) string {
	switch u {
	case UnitPerCore:
		return strconv.FormatFloat(v, 'f', 1, 64)
	case UnitBytes:
		return short(v/gib) + " GiB"
	case UnitRate:
		return short(v/mib) + " MiB/s"
	case UnitPercent:
		return short(v) + " %"
	case UnitPressure:
		return string(pressureNames[v])
	}
	return short(v)
}

// short is v with one decimal, without a trailing zero.
func short(v float64) string {
	if s := fmt.Sprintf("%.1f", v); s[len(s)-1] != '0' {
		return s
	}
	return fmt.Sprintf("%.0f", v)
}

// Lasted is " for 2 min" when the verdict says how long its value lasted, else empty.
func (v Verdict) Lasted() string {
	if v.For <= 0 {
		return ""
	}
	return " for " + short(v.For.Minutes()) + " min"
}
