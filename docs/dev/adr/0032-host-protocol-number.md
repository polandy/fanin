# ADR-0032: a worker host is served by its protocol number, not its build

## Status

Accepted. Amends [ADR-0027](0027-remote-hosts-over-ssh.md).

## Context

A remote worker host was `version_mismatch` unless its `fanin` reported exactly `fanind`'s build version. `fanind`
rebuilds itself after every merge, so after each merge every host was refused until the new build was installed there:
no worker started and its live runs were parked as `unknown`. Almost no merge changes what the two say to each other.

## Decision

1. `pkg/faninmcp` has two integer constants. `Protocol` numbers the interface between the host's `fanin` and `fanind`
   and rises with every change of it, compatible or not. `MinProtocol` is the oldest number `fanind` serves and rises
   only when a change breaks an older host or a guard check needs new code in the host's binary. No SemVer, no
   capability list, no config key.
2. `fanin host-probe` prints the number as `protocol`; its command line does not change.
3. The health monitor gets both bounds from `cmd/fanind`.
4. A host is `version_mismatch` when it prints no number, or one below `MinProtocol` or above `Protocol`. In range,
   the build version no longer decides the state.
5. An `up` host of another build carries the note `other build <version>`.
6. Local workers get no check: a live run cannot be refused, and they use the same interface.

The exact rules are in the [remote-hosts spec](../spec/remote-hosts.md#health-rh-28-to-rh-31).

## Rejected

- **A hash of the interface:** an exact match under another name.
- **A capability list:** no optional feature exists.
- **`fanind` installs its build before a spawn:** it swaps the binary under live runs and does not remove the need for
  compatibility across a deploy.
- **A versioned path per build:** the host needs garbage collection.

## Consequences

- A merge that does not touch the interface leaves every host `up`.
- The number is raised by hand: a change to what the host's `fanin` sends, accepts or is called with raises
  `Protocol`; one that breaks an older host, or a guard check that needs new host code, also raises `MinProtocol` and
  is named in the PR description. A CI check of the interface is a follow-up task.
