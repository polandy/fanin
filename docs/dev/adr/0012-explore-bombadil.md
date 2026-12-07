# ADR-0012: Scheduled exploration runs with Bombadil, nightly and never a gate

Status: accepted

## Context

Projects' UI bugs surface late: the unit and end-to-end suites check what someone thought of. A property-based
fuzzer (Bombadil, MIT, [repo](https://github.com/antithesishq/bombadil)) explores an app on its own and reports
violations of properties. The spec ([explore](../spec/explore.md)) lists what was verified in its manual and release
notes. Two facts decide the design: there is **no documented seed** (UNVERIFIED), and replay (`--reproduce`) is
documented as "best-effort, fails on divergence" and "not guaranteed". The exit code of a tool error is only the
generic `1`, and Chromium supply and Playwright compatibility are UNVERIFIED.

## Decision

1. **Nightly only, no PR gate.** An explore run is a scheduled bug hunt on the base branch. Its result is never a
   gate cause. Without a seed and a guaranteed replay a gate would be flaky by construction.
2. **Tool-neutral config.** `explore: {tool, specs, schedule, time_limit, launch, cleanup}`; `bombadil` is the only
   adapter. The daemon knows launch/cleanup, a trace path and findings, not Bombadil's flags; those live in the
   adapter.
3. **The project owns the instance.** `launch` prints the base URL of a fresh seeded instance, `cleanup` always
   runs, a URL matching production is refused. fanin never starts the app itself.
4. **Runs where the project is,** through `runtime.Runner`, one run per host, outside the worker slots.
5. **A finding is its trace.** Dedupe by a normalised fingerprint, `confirmed` only after a successful replay on a
   second fresh instance, one deterministic task per confirmed finding.
6. **Pinned tool.** Bombadil runs from a pinned Docker image tag or Nix ref on the project's host, with the
   browser inside it; the trace format breaks between releases, so a bump re-reads the spec's fact table.
7. **Timer row `explore:<project>`** like `module:<name>`: a missed night fires once.

## Alternatives

- **Gate on the PR head.** Rejected until replay is shown reliable (spec: re-decision rule, a new ADR).
- **Make explore an input module** ([ADR-0011](0011-input-modules.md)). Rejected: a module observes a forge source
  and decides about items; explore launches an instance, runs for minutes on a host lease and owns files. It reuses
  the timer pattern and the task-ID dedupe, nothing more.
- **A Bombadil-specific config block.** Rejected: the next tool would force an incompatible schema change.
- **fanin starts the app itself.** Rejected: it would need to know every project's stack and seed data.

## Consequences

- A finding found once may never replay; the owner sees `new` versus `confirmed` and decides. Noise is bounded by
  the fingerprint dedupe and the `ignored` status.
- The pilot has open questions (Chromium in the Playwright container, the tool-error exit code, the replay rate); the
  spec names each as UNVERIFIED and lists it under its coverage gaps.
- Traces can hold page content of the seeded instance: they stay on the host, are redacted in every text and
  expire (retention in the spec).
- Costs: up to `time_limit` of one host per project and night, one lease per host.
