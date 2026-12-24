package hostload

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	goruntime "runtime"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"
)

const (
	pageSize  = 4096
	diskA     = "/srv/work"
	diskNew   = "/srv/work/not/yet"
	diskBroke = "/mnt/broken"
)

var errSource = errors.New("source failed")

func ptr[T any](v T) *T { return &v }

// fakeStatfs knows /srv/work and fails on /mnt; everything else does not exist.
func fakeStatfs(path string) (free, total uint64, err error) {
	switch path {
	case diskA, "/":
		return 100, 400, nil
	case diskBroke:
		return 0, 0, errSource
	}
	return 0, 0, fs.ErrNotExist
}

func linuxFiles() fstest.MapFS {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		"sys/devices/system/cpu/online": file("0-3,6\n"),
		"proc/loadavg":                  file("1.50 0.75 0.25 2/345 6789\n"),
		"proc/meminfo":                  file("MemTotal:       8000 kB\nMemFree:         100 kB\nMemAvailable:    2000 kB\n"),
		"proc/vmstat":                   file("pswpin 1\npswpout 5\n"),
		"proc/stat":                     file("cpu  10 1 20 100 30 2 3 4 7 0\ncpu0 1 1 1 1 1 1 1 1 1 1\n"),
	}
}

func readLinux(files fstest.MapFS, disks ...string) Reading {
	r := LinuxReader{FS: files, Statfs: fakeStatfs, PageSize: pageSize}
	return r.Read(context.Background(), disks)
}

type fakeDarwin struct {
	sysctls map[string][]byte
	vmStat  string
	vmErr   error
	cpu     CPU
	cpuErr  error
}

func (f fakeDarwin) Sysctl(name string) ([]byte, error) {
	if v, ok := f.sysctls[name]; ok {
		return v, nil
	}
	return nil, errSource
}

func (f fakeDarwin) VMStat(context.Context) ([]byte, error) { return []byte(f.vmStat), f.vmErr }

func (f fakeDarwin) CPUTicks() (CPU, error) { return f.cpu, f.cpuErr }

func u32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }
func u64(v uint64) []byte { return binary.LittleEndian.AppendUint64(nil, v) }

// loadavg is the struct of vm.loadavg: three fixed-point loads, padding, the scale.
func loadavg(one uint32, scale uint64) []byte {
	b := append(u32(one), u32(0)...)
	b = append(b, u32(0)...)
	b = append(b, u32(0)...)
	return append(b, u64(scale)...)
}

const vmStatOut = `Mach Virtual Memory Statistics: (page size of 4096 bytes)
Pages free:                              100.
Pages active:                            900.
Pages inactive:                          200.
Pages speculative:                        50.
Pages purgeable:                         150.
Swapouts:                                  5.
`

func darwinSource() fakeDarwin {
	return fakeDarwin{
		sysctls: map[string][]byte{
			"hw.logicalcpu": u32(5), "vm.loadavg": loadavg(3072, 2048), "hw.memsize": u64(8192000),
			"kern.memorystatus_vm_pressure_level": u32(2),
		},
		vmStat: vmStatOut,
		cpu:    CPU{Busy: 40, Total: 170},
	}
}

func readDarwin(src fakeDarwin, disks ...string) Reading {
	r := DarwinReader{Source: src, Statfs: fakeStatfs}
	return r.Read(context.Background(), disks)
}

func TestLD11LinuxAndMacOSParseToTheSameFields(t *testing.T) {
	want := Reading{
		OS: goruntime.GOOS, Arch: goruntime.GOARCH,
		Cores: ptr(5), Load1: ptr(1.5),
		MemoryAvailable: ptr(uint64(2048000)), MemoryTotal: ptr(uint64(8192000)),
		SwapOut: ptr(uint64(5 * pageSize)),
		CPU:     &CPU{Busy: 40, Total: 170},
		Disks:   []Disk{{Path: diskA, Free: 100, Total: 400}},
	}
	t.Run("linux", func(t *testing.T) {
		if d := cmp.Diff(want, readLinux(linuxFiles(), diskA)); d != "" {
			t.Errorf("reading (-want +got):\n%s", d)
		}
	})
	t.Run("macos", func(t *testing.T) {
		mac := want
		mac.MemoryPressure = ptr(PressureWarn)
		mac.MemoryAvailable = ptr(uint64(500 * pageSize))
		if d := cmp.Diff(mac, readDarwin(darwinSource(), diskA)); d != "" {
			t.Errorf("reading (-want +got):\n%s", d)
		}
	})
}

func TestLD11MissingLinuxSourceLeavesItsFieldAbsent(t *testing.T) {
	full := readLinux(linuxFiles())
	cases := []struct {
		name, file, content string
		drop                func(*Reading)
	}{
		{"no_online_cpus", "sys/devices/system/cpu/online", "", func(r *Reading) { r.Cores = nil }},
		{"a_reversed_cpu_range", "sys/devices/system/cpu/online", "3-1", func(r *Reading) { r.Cores = nil }},
		{"a_cpu_list_that_is_no_number", "sys/devices/system/cpu/online", "0-x", func(r *Reading) { r.Cores = nil }},
		{"no_loadavg", "proc/loadavg", "", func(r *Reading) { r.Load1 = nil }},
		{"a_malformed_loadavg", "proc/loadavg", "1.50", func(r *Reading) { r.Load1 = nil }},
		{"a_negative_load", "proc/loadavg", "-1 0 0 1/2 3", func(r *Reading) { r.Load1 = nil }},
		{"a_load_that_is_no_number", "proc/loadavg", "NaN 0 0 1/2 3", func(r *Reading) { r.Load1 = nil }},
		{"no_meminfo", "proc/meminfo", "", func(r *Reading) { r.MemoryAvailable, r.MemoryTotal = nil, nil }},
		{"no_mem_available", "proc/meminfo", "MemTotal: 8000 kB\n", func(r *Reading) { r.MemoryAvailable = nil }},
		{"a_negative_mem_total", "proc/meminfo", "MemTotal: -1 kB\nMemAvailable: 2000 kB\n", func(r *Reading) { r.MemoryTotal = nil }},
		{"no_pswpout", "proc/vmstat", "pswpin 1\n", func(r *Reading) { r.SwapOut = nil }},
		{"a_counter_that_is_no_number", "proc/vmstat", "pswpout many\n", func(r *Reading) { r.SwapOut = nil }},
		{"a_short_cpu_line", "proc/stat", "cpu 1 2 3\n", func(r *Reading) { r.CPU = nil }},
		{"a_negative_tick", "proc/stat", "cpu 1 -2 3 4 5 6 7 8\n", func(r *Reading) { r.CPU = nil }},
		{"no_cpu_line", "proc/stat", "intr 1\n", func(r *Reading) { r.CPU = nil }},
	}
	for _, c := range cases {
		t.Run("LD-11_"+c.name, func(t *testing.T) {
			files := linuxFiles()
			files[c.file] = &fstest.MapFile{Data: []byte(c.content)}
			want := full
			c.drop(&want)
			if d := cmp.Diff(want, readLinux(files)); d != "" {
				t.Errorf("reading (-want +got):\n%s", d)
			}
		})
	}
	t.Run("LD-11_an_unreadable_file", func(t *testing.T) {
		files := linuxFiles()
		delete(files, "proc/loadavg")
		if got := readLinux(files); got.Load1 != nil || got.Cores == nil {
			t.Errorf("reading = %+v, want only load1 absent", got)
		}
	})
}

func TestLD11MissingMacOSSourceLeavesItsFieldAbsent(t *testing.T) {
	full := readDarwin(darwinSource())
	sysctl := func(name string, v []byte) func(*fakeDarwin) {
		return func(f *fakeDarwin) {
			if v == nil {
				delete(f.sysctls, name)
				return
			}
			f.sysctls[name] = v
		}
	}
	noPages := func(r *Reading) { r.MemoryAvailable, r.SwapOut = nil, nil }
	cases := []struct {
		name   string
		break_ func(*fakeDarwin)
		drop   func(*Reading)
	}{
		{"cores_sysctl_errors", sysctl("hw.logicalcpu", nil), func(r *Reading) { r.Cores = nil }},
		{"cores_of_the_wrong_size", sysctl("hw.logicalcpu", u64(5)), func(r *Reading) { r.Cores = nil }},
		{"zero_cores", sysctl("hw.logicalcpu", u32(0)), func(r *Reading) { r.Cores = nil }},
		{"loadavg_errors", sysctl("vm.loadavg", nil), func(r *Reading) { r.Load1 = nil }},
		{"a_cut_loadavg", sysctl("vm.loadavg", u32(1)), func(r *Reading) { r.Load1 = nil }},
		{"a_loadavg_without_scale", sysctl("vm.loadavg", loadavg(1, 0)), func(r *Reading) { r.Load1 = nil }},
		{"memsize_errors", sysctl("hw.memsize", nil), func(r *Reading) { r.MemoryTotal = nil }},
		{"memsize_of_the_wrong_size", sysctl("hw.memsize", u32(1)), func(r *Reading) { r.MemoryTotal = nil }},
		{"pressure_errors", sysctl("kern.memorystatus_vm_pressure_level", nil), func(r *Reading) { r.MemoryPressure = nil }},
		{"an_unknown_pressure_level", sysctl("kern.memorystatus_vm_pressure_level", u32(3)), func(r *Reading) { r.MemoryPressure = nil }},
		{"vm_stat_fails", func(f *fakeDarwin) { f.vmErr = errSource }, noPages},
		{"vm_stat_without_a_page_size", func(f *fakeDarwin) { f.vmStat = "Pages free: 1.\nSwapouts: 1.\n" }, noPages},
		{"vm_stat_without_inactive_pages", func(f *fakeDarwin) {
			f.vmStat = "(page size of 4096 bytes)\nPages free: 1.\nPages speculative: 1.\nPages purgeable: 1.\nSwapouts: 5.\n"
		}, func(r *Reading) { r.MemoryAvailable = nil }},
		{"a_negative_swapouts_counter", func(f *fakeDarwin) {
			f.vmStat = "(page size of 4096 bytes)\nPages free: 100.\nPages inactive: 200.\nPages speculative: 50.\nPages purgeable: 150.\nSwapouts: -5.\n"
		}, func(r *Reading) { r.SwapOut = nil }},
		{"cpu_ticks_fail", func(f *fakeDarwin) { f.cpuErr = errSource }, func(r *Reading) { r.CPU = nil }},
	}
	for _, c := range cases {
		t.Run("LD-11_"+c.name, func(t *testing.T) {
			src := darwinSource()
			c.break_(&src)
			want := full
			c.drop(&want)
			if d := cmp.Diff(want, readDarwin(src)); d != "" {
				t.Errorf("reading (-want +got):\n%s", d)
			}
		})
	}
}

func TestLD11DiskOfAPathNotThereYetIsItsNearestParents(t *testing.T) {
	got := readLinux(linuxFiles(), diskNew, diskBroke, "/srv/other").Disks
	want := []Disk{{Path: diskNew, Free: 100, Total: 400}, {Path: "/srv/other", Free: 100, Total: 400}}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("disks (-want +got):\n%s", d)
	}
	none := func(string) (uint64, uint64, error) { return 0, 0, fs.ErrNotExist }
	r := LinuxReader{FS: linuxFiles(), Statfs: none, PageSize: pageSize}
	if got := r.Read(context.Background(), []string{diskA}).Disks; got != nil {
		t.Errorf("disks = %+v, want none when not even the root can be measured", got)
	}
}
