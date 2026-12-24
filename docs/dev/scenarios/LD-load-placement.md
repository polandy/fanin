## Load-aware placement

Hosts, labels and needs ([`spec/placement.md`](../spec/placement.md)) and the doctor rows of a listed host
([`spec/remote-hosts.md`](../spec/remote-hosts.md#doctor-rh-29)). The scenarios cover the config and doctor side; how
a start chooses a host is not built.

**LD-15**
- Given: a project with `hosts: [a, b]`; host a states `docker`, host b `gpu`.
- Then: default needs or a rule that no one host of the list can meet fail the config load, naming the project, the
  label and the fix; an `os:` or `arch:` need does not. `labels: [os:linux]`, an upper-case or spaced label, a
  `needs_rules` entry without needs, `host` beside `hosts`, an unknown host, an empty or repeated list and two hosts
  with one `mirror_dir` fail the load. A valid file loads, `TaskNeeds` returns the union, and `host: a` loads as
  `hosts: [a]`.
- Source: —. Test: `internal/config` `TestLD15HostsList`, `TestLD15Needs`, `TestLD15ReloadClasses`. Mark: CHANGES (new).

**LD-16**
- Given: `host_check` passes on A, fails on B and cannot be read on C.
- Then: `fanin doctor` prints three `host-toolchain` rows with their reasons; an ssh failure or a timeout is a
  failure, never a pass. A stated `docker` whose check fails is a `host-label` warning, not a failure, and the label
  stays.
- Source: —. Test: `internal/doctor` `TestLD16HostToolchain`, `TestLD16HostLabel`. Mark: CHANGES (new).
