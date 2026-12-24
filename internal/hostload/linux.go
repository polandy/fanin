package hostload

import (
	"context"
	"io/fs"
	"math"
	"strconv"
	"strings"
)

// The sources of the Linux reader, relative to the root.
const (
	fileOnline  = "sys/devices/system/cpu/online"
	fileLoadavg = "proc/loadavg"
	fileMeminfo = "proc/meminfo"
	fileVMStat  = "proc/vmstat"
	fileStat    = "proc/stat"
)

const (
	kib = 1024
	// The cpu line of proc/stat: user to steal are counted, guest time is already in user.
	statTicks  = 8
	statIdle   = 3
	statIOWait = 4
)

// LinuxReader reads the files under FS, the filesystem root.
type LinuxReader struct {
	FS     fs.FS
	Statfs StatfsFunc
	// PageSize turns the pages of pswpout into bytes.
	PageSize int
}

// Read implements Reader.
func (l LinuxReader) Read(_ context.Context, disks []string) Reading {
	r := newReading()
	r.Cores = parseCPUList(l.file(fileOnline))
	r.Load1 = parseLoad(l.file(fileLoadavg))
	meminfo := l.file(fileMeminfo)
	r.MemoryAvailable = scaled(field(meminfo, "MemAvailable:"), kib)
	r.MemoryTotal = scaled(field(meminfo, "MemTotal:"), kib)
	r.SwapOut = scaled(field(l.file(fileVMStat), "pswpout"), uint64(max(l.PageSize, 0)))
	r.CPU = parseStat(l.file(fileStat))
	r.Disks = measure(l.Statfs, disks)
	return r
}

// file is the content of name, empty when it cannot be read: every parser then leaves its field absent.
func (l LinuxReader) file(name string) string {
	b, err := fs.ReadFile(l.FS, name)
	if err != nil {
		return ""
	}
	return string(b)
}

// field is the number after key on its line.
func field(content, key string) *uint64 {
	for line := range strings.Lines(content) {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == key {
			return number(f[1])
		}
	}
	return nil
}

func number(s string) *uint64 {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func scaled(n *uint64, factor uint64) *uint64 {
	if n == nil || factor == 0 || *n > math.MaxUint64/factor {
		return nil
	}
	v := *n * factor
	return &v
}

// parseCPUList counts a list such as 0-3,6.
func parseCPUList(s string) *int {
	total := 0
	for part := range strings.SplitSeq(strings.TrimSpace(s), ",") {
		first, last, isRange := strings.Cut(part, "-")
		if !isRange {
			last = first
		}
		a, errA := strconv.Atoi(first)
		b, errB := strconv.Atoi(last)
		if errA != nil || errB != nil || a < 0 || b < a {
			return nil
		}
		total += b - a + 1
	}
	return &total
}

// parseLoad is the 1-minute load of a loadavg line.
func parseLoad(s string) *float64 {
	f := strings.Fields(s)
	if len(f) < 3 {
		return nil
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func parseStat(content string) *CPU {
	for line := range strings.Lines(content) {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != "cpu" {
			continue
		}
		if len(f) <= statTicks {
			return nil
		}
		var c CPU
		for i, s := range f[1 : statTicks+1] {
			n := number(s)
			if n == nil {
				return nil
			}
			c.Total += *n
			if i != statIdle && i != statIOWait {
				c.Busy += *n
			}
		}
		return &c
	}
	return nil
}
