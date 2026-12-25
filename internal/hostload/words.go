package hostload

import (
	"fmt"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/model"
)

const mib = 1 << 20

// pressureNames are the pressure levels in words.
var pressureNames = map[float64]Pressure{PressureLevelNormal: PressureNormal, PressureLevelWarn: PressureWarn,
	PressureLevelCritical: PressureCritical}

// Words is the measure of a full host for the owner, with its value and limit: "load 1.4 per core, limit 1.0"; for an
// unknown host it is the reason.
func (v Verdict) Words() string {
	if v.Reason != "" {
		return v.Reason
	}
	value, limit := inUnit(v.Unit, v.Value), inUnit(v.Unit, v.Limit)
	switch v.Measure {
	case model.HostMeasureWorkers:
		return value + " of " + limit + " workers"
	case model.HostMeasureLoad:
		return "load " + value + " per core, limit " + limit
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

// readyWords say why the tasks behind the ready kind wait: nothing does (SCENARIOS LD-28).
const readyWords = "nothing holds them, yet none starts"

// IdleSentence says the idle cause c of host, free for idleFor, in one sentence (SCENARIOS LD-22): "Host far: 3 of 4
// places free for 15 min while 5 tasks wait. 4 stand behind t-1, which is running." The end reuses the root's words
// of the wait; a wait without a root gives its short text.
func IdleSentence(host string, c IdleCause, maxWorkers int, idleFor time.Duration) string {
	head := fmt.Sprintf("Host %s: %d of %d places free for %d min while %d %s.", host, c.Free, maxWorkers,
		int(idleFor/time.Minute), c.Waiting, count(c.Waiting, "task waits", "tasks wait"))
	w := c.Wait()
	switch {
	case w.Kind == model.WaitReady:
		return fmt.Sprintf("%s %d of them %s: %s.", head, c.Behind, count(c.Behind, "waits", "wait"), readyWords)
	case w.Root == "":
		return fmt.Sprintf("%s %d of them %s: %s.", head, c.Behind, count(c.Behind, "waits", "wait"), w.Short)
	}
	behind := fmt.Sprintf("%s %d %s behind %s", head, c.Behind, count(c.Behind, "stands", "stand"), w.Root)
	if w.RootProject != "" {
		behind += " in " + w.RootProject
	}
	clause, ok := w.RootClause()
	switch {
	case ok && w.RootProject == "":
		return behind + ", which " + clause + "."
	case ok:
		return behind + ": " + clause + "."
	}
	return behind + ": " + w.Text + "."
}

// count is one when n is 1, else many.
func count(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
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
