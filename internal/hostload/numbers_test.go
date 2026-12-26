package hostload

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// TestUI38NumbersCarryEachMeasureWithItsLimit: the four numbers a view prints, each with the limit it is judged by.
func TestUI38NumbersCarryEachMeasureWithItsLimit(t *testing.T) {
	h := newHost()
	h.MaxWorkers, h.Workers = 6, 4
	h.read(idle(perCore(0.5), memory(30, 100), disk(40, 200)))
	got := h.Numbers(h.clk.Now())
	want := Numbers{
		Load:          &Number{Value: 0.5, Limit: LoadFullAt},
		MemoryBytes:   &Number{Value: 30 * gib, Limit: MemoryFullBytes},
		MemoryPercent: &Number{Value: 30, Limit: MemoryFullPercent},
		DiskBytes:     &Number{Value: 40 * gib, Limit: DiskFullBytes},
		Workers:       Number{Value: 4, Limit: 6},
		Age:           ptr(time.Duration(0)),
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("Numbers (-want +got):\n%s", d)
	}
}

// TestUI38NumbersCountTheChargeOfUnsettledStarts: the load and memory are those the judge sees, charged.
func TestUI38NumbersCountTheChargeOfUnsettledStarts(t *testing.T) {
	h := newHost()
	h.read(idle(perCore(0.0), memory(30, 100)))
	h.Starts = []Start{{At: h.clk.Now()}}
	got := h.Numbers(h.clk.Now())
	if got.Settling != 1 {
		t.Errorf("Settling = %d, want 1", got.Settling)
	}
	if want := float64(ChargeCores) / testCores; got.Load.Value != want {
		t.Errorf("Load = %v, want %v", got.Load.Value, want)
	}
	if want := float64(30*gib - ChargeBytes); got.MemoryBytes.Value != want {
		t.Errorf("MemoryBytes = %v, want %v", got.MemoryBytes.Value, want)
	}
}

// TestUI38NumbersOfAHostWithoutAFreshReading: no measure is shown from a reading that judges nothing; the age is.
func TestUI38NumbersOfAHostWithoutAFreshReading(t *testing.T) {
	h := newHost()
	h.MaxWorkers, h.Workers = 6, 2
	if got := h.Numbers(h.clk.Now()); got.Load != nil || got.Age != nil || got.Workers.Value != 2 {
		t.Errorf("no reading: Numbers = %+v, want no measures and no age", got)
	}
	h.read(idle())
	h.clk.Advance(StaleAfter + time.Second)
	got := h.Numbers(h.clk.Now())
	if got.Load != nil || got.MemoryBytes != nil || got.DiskBytes != nil {
		t.Errorf("stale reading: Numbers = %+v, want no measures", got)
	}
	if got.Age == nil || *got.Age != StaleAfter+time.Second {
		t.Errorf("stale reading: Age = %v, want %v", got.Age, StaleAfter+time.Second)
	}
}

// TestUI38NumbersMissingFieldsAreAbsent: a measure the reading lacks is absent, never zero; the tightest disk speaks.
func TestUI38NumbersMissingFieldsAreAbsent(t *testing.T) {
	h := newHost()
	h.Disks = []string{testDisk, otherDisk}
	h.read(idle(func(r *Reading) {
		r.Load1, r.MemoryAvailable = nil, nil
		r.Disks = []Disk{{Path: testDisk, Free: 50 * gib, Total: 100 * gib}, {Path: otherDisk, Free: 20 * gib, Total: 100 * gib}}
	}))
	got := h.Numbers(h.clk.Now())
	if got.Load != nil || got.MemoryBytes != nil || got.MemoryPercent != nil {
		t.Errorf("Numbers = %+v, want no load and no memory", got)
	}
	if got.DiskBytes == nil || got.DiskBytes.Value != 20*gib {
		t.Errorf("DiskBytes = %+v, want the tightest disk, 20 GiB", got.DiskBytes)
	}
}
