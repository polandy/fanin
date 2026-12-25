package hostload

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS LD-17: the owner reads the measure, its value and the limit.
func TestLD17VerdictWords(t *testing.T) {
	for want, v := range map[string]Verdict{
		"6 of 6 workers":                          {Measure: model.HostMeasureWorkers, Value: 6, Limit: 6, Unit: UnitWorkers},
		"load 1.4 per core, limit 1.0":            {Measure: model.HostMeasureLoad, Value: 1.4, Limit: 1, Unit: UnitPerCore},
		"2 GiB memory left, limit 4 GiB":          {Measure: model.HostMeasureMemory, Value: 2 * gib, Limit: 4 * gib, Unit: UnitBytes},
		"2.5 % memory left, limit 10 %":           {Measure: model.HostMeasureMemory, Value: 2.5, Limit: 10, Unit: UnitPercent},
		"memory pressure " + string(PressureWarn): {Measure: model.HostMeasureMemory, Value: PressureLevelWarn, Unit: UnitPressure},
		"8 GiB free on /srv/work, limit 10 GiB":   {Measure: model.HostMeasureDisk, Path: testDisk, Value: 8 * gib, Limit: 10 * gib, Unit: UnitBytes},
		"3 % disk free, limit 5 %":                {Measure: model.HostMeasureDisk, Value: 3, Limit: 5, Unit: UnitPercent},
		"swap 12 MiB/s, limit 10 MiB/s":           {Measure: model.HostMeasureSwap, Value: 12 * mib, Limit: 10 * mib, Unit: UnitRate},
		"reading 95, limit 90":                    {Measure: model.HostMeasureReading, Value: 95, Limit: 90, Unit: UnitSeconds},
		"no reading yet":                          {Measure: model.HostMeasureReading, Reason: "no reading yet"},
	} {
		if got := v.Words(); got != want {
			t.Errorf("Words(%+v) = %q, want %q", v, got, want)
		}
	}
}

// see SCENARIOS LD-17: with no room anywhere the lowest charged load is chosen among the hosts with a reading.
func TestLD17LeastLoaded(t *testing.T) {
	at := func(load float64, workers int) Load {
		h := newHost()
		h.read(idle(perCore(load)))
		h.Workers = workers
		return h.Load
	}
	now := newHost().clk.Now().Add(ProbeInterval)
	unread := newHost().Load
	var got []int
	for _, hosts := range [][]Load{{at(2.5, 1), at(1.8, 9)}, {at(1.85, 3), at(1.8, 9)}, {at(1.8, 2), at(1.8, 2)},
		{unread, at(3, 1)}, {unread, unread}, nil} {
		got = append(got, LeastLoaded(hosts, now))
	}
	if d := cmp.Diff([]int{1, 0, 0, 1, -1, -1}, got); d != "" {
		t.Errorf("least loaded (-want +got):\n%s", d)
	}
}
