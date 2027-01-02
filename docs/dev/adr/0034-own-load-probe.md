# ADR-0034: fanind reads what it needs of a host with its own probe

## Status

Withdrawn as a load probe on 2027-01-02, with the load judgement of a start: nothing measures or weighs a host's
CPU, memory, load average or free disk any more. What stands is the smaller half of the decision: `fanin host-probe`
still answers `os`, `arch` and `cores` of its own build and measures the filesystems it is asked about, on the
channel and tick the health probe already had, because one source of these numbers with one meaning per field on
Linux and macOS still beats a second way to fail ([placement](../spec/placement.md#the-probe-answer)). The readers,
the judge, the modes and the keeper are gone.

## Context

A start is to be judged by the load of its host ([placement](../spec/placement.md)). A dashboard already shows these
numbers from Prometheus, so they could be read from there. `fanind` already makes one ssh call per worker host every
30 s (`fanin host-probe`, [remote hosts](../spec/remote-hosts.md#health-rh-28-to-rh-31)).

## Options

- **A.** `fanin host-probe` prints a reading; one reader per OS in the binary. Costs a reader for Linux and macOS to
  maintain, and a protocol number.
- **B.** `fanind` queries Prometheus. Costs a server, an exporter per host, a URL and a credential in the config, and
  queries that follow the exporter's metric names.

## Decision

Option A. Prometheus stays the dashboard.

- No extra dependency: the ssh channel, the `fanin` binary and the tick exist, and the protocol number already guarantees
  the reader matches.
- One cause of failure: a probe that fails already makes the host not `up`. A source of its own would lose every
  reading at once while the hosts are fine.
- One meaning per field on Linux and macOS, instead of two exporters with different names and meanings.
- At most 30 s old. A stopped exporter keeps answering with its last sample.

## Consequences

The fields are fanin's to define and to keep true on both systems ([placement](../spec/placement.md)). A new field
raises `faninmcp.Protocol`. The probe is stateless and prints counters and numbers of the moment; a consumer that
wants a rate takes the difference of two answers itself.
