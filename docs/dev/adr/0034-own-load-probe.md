# ADR-0034: fanind reads the load of a host with its own probe

## Status

Accepted.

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
raises `faninmcp.Protocol`.
A reading is a sample of 30 s, so the load fills a host only after four readings in a row
([hysteresis](../spec/placement.md#hysteresis)); a single high sample is what one test run gives.
