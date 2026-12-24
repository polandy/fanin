// Package hostload reads the load of the host it runs on and judges from such readings whether a host has room
// (spec placement.md).
package hostload

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	goruntime "runtime"
)

// ErrReading matches a load that is not the JSON reading.
var ErrReading = errors.New("hostload: not a load reading")

// Pressure is the memory pressure macOS reports.
type Pressure string

// The pressure levels of a Reading.
const (
	PressureNormal   Pressure = "normal"
	PressureWarn     Pressure = "warn"
	PressureCritical Pressure = "critical"
)

// Reading is one stateless reading of a host; a field that could not be read is absent, never zero.
type Reading struct {
	// OS and Arch are GOOS and GOARCH of the binary that reads.
	OS    string   `json:"os"`
	Arch  string   `json:"arch"`
	Cores *int     `json:"cores,omitempty"`
	Load1 *float64 `json:"load1,omitempty"`
	// MemoryAvailable and MemoryTotal are bytes.
	MemoryAvailable *uint64 `json:"memory_available,omitempty"`
	MemoryTotal     *uint64 `json:"memory_total,omitempty"`
	// MemoryPressure is macOS only.
	MemoryPressure *Pressure `json:"memory_pressure,omitempty"`
	// SwapOut counts the bytes swapped out since boot.
	SwapOut *uint64 `json:"swap_out,omitempty"`
	CPU     *CPU    `json:"cpu,omitempty"`
	// Disks has one entry per asked path that could be measured.
	Disks []Disk `json:"disks,omitempty"`
}

// CPU is the ticks of all CPUs since boot.
type CPU struct {
	Busy  uint64 `json:"busy"`
	Total uint64 `json:"total"`
}

// Disk is the filesystem of one asked path, in bytes.
type Disk struct {
	Path  string `json:"path"`
	Free  uint64 `json:"free"`
	Total uint64 `json:"total"`
}

// Reader reads the load of this host and of the filesystems of disks.
type Reader interface {
	Read(ctx context.Context, disks []string) Reading
}

func newReading() Reading { return Reading{OS: goruntime.GOOS, Arch: goruntime.GOARCH} }

// Decode reads a Reading strictly; on an error the Reading is empty, so every field is absent.
func Decode(raw []byte) (Reading, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r Reading
	if err := dec.Decode(&r); err != nil {
		return Reading{}, fmt.Errorf("%w: %w", ErrReading, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Reading{}, fmt.Errorf("%w: more than one value", ErrReading)
	}
	if err := r.check(); err != nil {
		return Reading{}, fmt.Errorf("%w: %w", ErrReading, err)
	}
	return r, nil
}

// check refuses values no reader prints.
func (r Reading) check() error {
	switch {
	case r.OS == "" || r.Arch == "":
		return fmt.Errorf("os %q, arch %q: both are required", r.OS, r.Arch)
	case r.Cores != nil && *r.Cores < 1:
		return fmt.Errorf("cores %d: below 1", *r.Cores)
	case r.Load1 != nil && *r.Load1 < 0:
		return fmt.Errorf("load1 %v: negative", *r.Load1)
	case r.CPU != nil && r.CPU.Busy > r.CPU.Total:
		return fmt.Errorf("cpu busy %d: above total %d", r.CPU.Busy, r.CPU.Total)
	}
	if p := r.MemoryPressure; p != nil && *p != PressureNormal && *p != PressureWarn && *p != PressureCritical {
		return fmt.Errorf("memory_pressure %q: not normal, warn or critical", *p)
	}
	for _, d := range r.Disks {
		if d.Path == "" {
			return errors.New("disk without a path")
		}
	}
	return nil
}
