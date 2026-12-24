# Load-aware placement

A start is to be judged by the load of its worker host ([concept](../concepts/load-placement.md)). Built so far: the reading and its transport
([ADR-0034](../adr/0034-own-load-probe.md)). Nothing judges a reading or holds a start.

## The reading

`internal/hostload` reads it. The reader is stateless and prints counters; a rate is the difference of two readings.
A field it cannot read is absent, never zero.

| Field | Unit | Linux | macOS |
|---|---|---|---|
| `os`, `arch` | | `GOOS` and `GOARCH` of the host's binary | the same |
| `cores` | CPUs | `/sys/devices/system/cpu/online` | `hw.logicalcpu` |
| `load1` | | `/proc/loadavg`: runnable tasks and tasks waiting for disk | `vm.loadavg`: runnable threads only |
| `memory_available` | bytes | `MemAvailable` of `/proc/meminfo` | free, inactive, purgeable and speculative pages of `vm_stat` |
| `memory_total` | bytes | `MemTotal` of `/proc/meminfo` | `hw.memsize` |
| `memory_pressure` | `normal`, `warn`, `critical` | absent | `kern.memorystatus_vm_pressure_level` |
| `swap_out` | bytes since boot | `pswpout` of `/proc/vmstat`, times the page size | `Swapouts` of `vm_stat`, times its page size |
| `cpu` | `busy`, `total` ticks since boot | the `cpu` line of `/proc/stat`; idle and iowait are not busy | absent: the host ticks need a Mach call, so cgo |
| `disks` | per asked path: `path`, `free`, `total` in bytes | `statfs`, free for an unprivileged process | the same |

- A disk path that does not exist yet is measured at its nearest existing parent and keeps its asked name: a new host
  has no `worktree_dir` before its first start. A path that cannot be measured has no entry.
- `hostload.Decode` is strict: an unknown field, a negative or non-numeric counter, a missing `os` or `arch` or a
  second value make the whole reading absent.

## Transport

`fanin host-probe` prints the reading as `load` ([remote hosts](remote-hosts.md#the-load-in-the-probe-answer)).
`fanind` keeps the newest reading of each remote host in memory. `local` is not read yet.
