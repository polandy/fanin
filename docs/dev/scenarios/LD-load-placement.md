## Load-aware placement

The load reading of a worker host ([`spec/placement.md`](../spec/placement.md), [ADR-0034](../adr/0034-own-load-probe.md)).
The judging of a reading is not built yet: the parts of LD-5 (a host is `unknown`) and LD-11 (pressure `warn` makes a
host full) that judge stay in the [concept](../concepts/load-placement.md) until it is.

**LD-5**
- A probe answer without `memory_available`, or whose `load` is not the JSON reading, gives a reading that reports the
  field as absent, never zero; the host's state does not change. A host of an older `fanin` stays `up` without a load and
  gets no `--disk`; an upgraded one gets it on the next probe; a failed probe forgets the last answer.
- Source: —. Test: `internal/hostload` `TestLD5ReadingWithoutMemoryAvailable`, `TestLD5ALoadThatIsNotTheReadingGivesNoFields`, `TestLD5AReadingSurvivesTheWire`; `internal/hosthealth` `TestLD5AnOlderHostStaysUpAndIsNeverAskedForDisks`, `TestLD5AnUpgradedHostIsAskedForDisksOnTheNextProbe`, `TestLD5AFailedProbeForgetsTheLastAnswer`, `TestLD5AnUnreadableLoadIsLoggedAndChangesNoState`, `TestLD5NoLoadOfAHostThatIsNotProbed`; `cmd/fanind` `TestLD5EveryListedHostIsAskedForItsProjectsDisks`; `pkg/faninmcp` `TestLD5LoadRaisedTheProtocolOnly`. Mark: CHANGES (new).

**LD-11**
- Linux and macOS fixtures of the reader's sources parse to the same fields; a missing or unreadable source leaves its
  field absent, never zero. A disk path that does not exist yet is measured at its nearest existing parent.
- Source: —. Test: `internal/hostload` `TestLD11LinuxAndMacOSParseToTheSameFields`, `TestLD11MissingLinuxSourceLeavesItsFieldAbsent`, `TestLD11MissingMacOSSourceLeavesItsFieldAbsent`, `TestLD11DiskOfAPathNotThereYetIsItsNearestParents`; `cmd/fanin` `TestLD11HostProbeGolden`, `TestLD11HostProbeWithADiskThatCannotBeMeasured`. Mark: CHANGES (new).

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
