package hostload

import (
	"math"
	"slices"
	"time"
)

// Number is a measure and the limit it is judged by, in the unit of its field.
type Number struct{ Value, Limit float64 }

// Numbers are what a view prints of a host: each measure with its full limit. A measure the reading lacks is nil.
type Numbers struct {
	// Load is the charged load per core, MemoryBytes and MemoryPercent the charged available memory, DiskBytes the
	// free bytes of the tightest judged disk.
	Load, MemoryBytes, MemoryPercent, DiskBytes *Number
	// Workers is the live workers against max_workers.
	Workers Number
	// Settling counts the starts still charged.
	Settling int
	// Age is the age of the last reading, nil before the first.
	Age *time.Duration
}

// Numbers are the measures of the host at now. A reading older than StaleAfter shows its age and no measure.
func (h Load) Numbers(now time.Time) Numbers {
	n := Numbers{Workers: Number{Value: float64(h.Workers), Limit: float64(h.MaxWorkers)}, Settling: h.unsettled(now)}
	s := h.State
	if s.at.IsZero() {
		return n
	}
	age := now.Sub(s.at)
	n.Age = &age
	if !s.fresh(now) {
		return n
	}
	r := s.reading
	if g, missing := loadGauge(r, n.Settling); missing == "" {
		n.Load = &Number{Value: g.value, Limit: LoadFullAt}
	}
	if r.MemoryAvailable != nil && r.MemoryTotal != nil && *r.MemoryTotal > 0 {
		left := max(float64(*r.MemoryAvailable)-ChargeBytes*float64(n.Settling), 0)
		n.MemoryBytes = &Number{Value: left, Limit: MemoryFullBytes}
		n.MemoryPercent = &Number{Value: percentOf(left, *r.MemoryTotal), Limit: MemoryFullPercent}
	}
	free := math.MaxFloat64
	for _, p := range h.Disks {
		if i := slices.IndexFunc(r.Disks, func(d Disk) bool { return d.Path == p }); i >= 0 {
			free = min(free, float64(r.Disks[i].Free))
		}
	}
	if free != math.MaxFloat64 {
		n.DiskBytes = &Number{Value: free, Limit: DiskFullBytes}
	}
	return n
}
