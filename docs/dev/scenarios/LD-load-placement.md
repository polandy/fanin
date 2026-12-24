## Load-aware placement

The load reading of a worker host ([`spec/placement.md`](../spec/placement.md), [ADR-0034](../adr/0034-own-load-probe.md)).
The judging of a reading is not built yet: the parts of LD-5 (a host is `unknown`) and LD-11 (pressure `warn` makes a
host full) that judge stay in the [concept](../concepts/load-placement.md) until it is.

**LD-5**
- A probe answer without `memory_available`, or whose `load` is not the JSON reading, gives a reading that reports the
  field as absent, never zero; the host's state does not change. A host of an older `fanin` stays `up` without a load and
  gets no `--disk`; an upgraded one gets it on the next probe; a failed probe forgets the last answer.
- Source: —. Test: `internal/hostload` `TestLD5ReadingWithoutMemoryAvailable`, `TestLD5ALoadThatIsNotTheReadingGivesNoFields`, `TestLD5AReadingSurvivesTheWire`; `internal/hosthealth` `TestLD5AnOlderHostStaysUpAndIsNeverAskedForDisks`, `TestLD5AnUpgradedHostIsAskedForDisksOnTheNextProbe`, `TestLD5AFailedProbeForgetsTheLastAnswer`, `TestLD5AnUnreadableLoadIsLoggedAndChangesNoState`, `TestLD5NoLoadOfAHostThatIsNotProbed`; `pkg/faninmcp` `TestLD5LoadRaisedTheProtocolOnly`. Mark: CHANGES (new).

**LD-11**
- Linux and macOS fixtures of the reader's sources parse to the same fields; a missing or unreadable source leaves its
  field absent, never zero. A disk path that does not exist yet is measured at its nearest existing parent.
- Source: —. Test: `internal/hostload` `TestLD11LinuxAndMacOSParseToTheSameFields`, `TestLD11MissingLinuxSourceLeavesItsFieldAbsent`, `TestLD11MissingMacOSSourceLeavesItsFieldAbsent`, `TestLD11DiskOfAPathNotThereYetIsItsNearestParents`; `cmd/fanin` `TestLD11HostProbeGolden`, `TestLD11HostProbeWithADiskThatCannotBeMeasured`. Mark: CHANGES (new).
