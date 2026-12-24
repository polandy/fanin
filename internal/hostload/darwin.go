package hostload

import (
	"context"
	"encoding/binary"
	"regexp"
	"strings"
)

// The sysctls of the macOS reader.
const (
	sysctlCores    = "hw.logicalcpu"
	sysctlLoadavg  = "vm.loadavg"
	sysctlMemsize  = "hw.memsize"
	sysctlPressure = "kern.memorystatus_vm_pressure_level"
)

// struct loadavg: three fixed-point loads, padding, then the scale.
const (
	loadavgSize  = 24
	loadavgScale = 16
)

// vmStatAvailable are the page counts of vm_stat that add up to the available memory.
var vmStatAvailable = []string{"Pages free", "Pages inactive", "Pages purgeable", "Pages speculative"}

var vmStatPageSize = regexp.MustCompile(`page size of (\d+) bytes`)

// DarwinSource is what the macOS reader asks the system.
type DarwinSource interface {
	// Sysctl is the raw value of a sysctl.
	Sysctl(name string) ([]byte, error)
	// VMStat is the output of vm_stat.
	VMStat(ctx context.Context) ([]byte, error)
	// CPUTicks is the host's CPU ticks.
	CPUTicks() (CPU, error)
}

// DarwinReader reads a macOS host.
type DarwinReader struct {
	Source DarwinSource
	Statfs StatfsFunc
}

// Read implements Reader.
func (d DarwinReader) Read(ctx context.Context, disks []string) Reading {
	r := newReading()
	if v := d.integer(sysctlCores, 4); v != nil && *v > 0 {
		n := int(*v)
		r.Cores = &n
	}
	r.Load1 = d.load()
	r.MemoryTotal = d.integer(sysctlMemsize, 8)
	r.MemoryPressure = d.pressure()
	if out, err := d.Source.VMStat(ctx); err == nil {
		r.MemoryAvailable, r.SwapOut = parseVMStat(string(out))
	}
	if c, err := d.Source.CPUTicks(); err == nil {
		r.CPU = &c
	}
	r.Disks = measure(d.Statfs, disks)
	return r
}

// integer is a little-endian sysctl of exactly size bytes (4 or 8).
func (d DarwinReader) integer(name string, size int) *uint64 {
	b, err := d.Source.Sysctl(name)
	if err != nil || len(b) != size {
		return nil
	}
	var v uint64
	if size == 4 {
		v = uint64(binary.LittleEndian.Uint32(b))
	} else {
		v = binary.LittleEndian.Uint64(b)
	}
	return &v
}

func (d DarwinReader) load() *float64 {
	b, err := d.Source.Sysctl(sysctlLoadavg)
	if err != nil || len(b) != loadavgSize {
		return nil
	}
	scale := binary.LittleEndian.Uint64(b[loadavgScale:])
	if scale == 0 {
		return nil
	}
	v := float64(binary.LittleEndian.Uint32(b)) / float64(scale)
	return &v
}

func (d DarwinReader) pressure() *Pressure {
	v := d.integer(sysctlPressure, 4)
	if v == nil {
		return nil
	}
	// The kernel's levels are bit values.
	p, ok := map[uint64]Pressure{1: PressureNormal, 2: PressureWarn, 4: PressureCritical}[*v]
	if !ok {
		return nil
	}
	return &p
}

// parseVMStat gives the available memory and the swapped out bytes.
func parseVMStat(out string) (available, swapOut *uint64) {
	m := vmStatPageSize.FindStringSubmatch(out)
	if m == nil {
		return nil, nil
	}
	size := number(m[1])
	if size == nil {
		return nil, nil
	}
	pages := map[string]*uint64{}
	for line := range strings.Lines(out) {
		if key, value, ok := strings.Cut(line, ":"); ok {
			pages[key] = number(strings.TrimSuffix(strings.TrimSpace(value), "."))
		}
	}
	var sum uint64
	for _, key := range vmStatAvailable {
		n := pages[key]
		if n == nil {
			return nil, scaled(pages["Swapouts"], *size)
		}
		sum += *n
	}
	return scaled(&sum, *size), scaled(pages["Swapouts"], *size)
}
