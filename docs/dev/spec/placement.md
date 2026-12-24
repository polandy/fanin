# Load-aware placement

Status: built are the config side (hosts, labels, needs) and the load reading with its transport
([ADR-0034](../adr/0034-own-load-probe.md)). Nothing judges a reading or holds a start: a task's first start goes
to the first host of its project's list, and the task then keeps it ([kept host](kept-host.md),
[concept](../concepts/load-placement.md)). Scenarios: [`LD`](../scenarios/LD-load-placement.md).

## Hosts of a project

`hosts` lists the hosts a project may use ([config](config.md#project-settings)); `host: a` means `[a]`. The first is
the home, where a task's first start goes. `path` and `worktree_dir` are the same on every host.

## Labels

A host has labels, like the `runs-on` of a CI runner. `os:<goos>` and `arch:<goarch>` are reserved for labels the
probe will measure; measuring is not built, so no host has them yet. A need may name one, but it may not be written
as a label (rule `label-name`). Every other label (`[a-z0-9][a-z0-9_.-]*`, at most 63
characters) is the owner's statement: `hosts.<name>.labels` in `hosts.yaml`, `local_labels` in `fanin.yaml` for
`local`.

## Needs

A task's needs are the union of its own needs (none until `task add` takes them), the project's `needs` and the
needs of every `needs_rules` entry whose label the task carries (`config.Project.TaskNeeds`).

Today needs are only checked when the config is loaded. No start is filtered by them: every task's first run
starts on the home, whether or not the home states its needs. When choosing a host is built, a host is allowed for a task only when it
has every needed label, a hard filter that no priority, fix lane or start now passes, and a task without needs may
start on every host of its project.

Needs that no host of the list can meet are refused, naming the project, the missing label and the fix (rule
`needs-unmet`). At config load one host must state every label of the project's `needs`, alone and together with
each rule's needs. `os:` and `arch:` needs are never judged at load: only a reading can tell, and there is none at load.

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

## Not in this concept

- A `prefers` list on a task (labels a host should have but need not): `needs` is meant as a hard filter.
