# Scheduled exploration runs (Bombadil pilot)

Status: design; slice 1 config block (EX-1) and the `internal/explore` runner and scheduler (EX-3 to EX-7, EX-10) are built; the CLI, host lease row, confirm, redaction and doctor rows are not. Decision: [ADR-0012](../adr/0012-explore-bombadil.md). Scenarios: EX-1 to
EX-24 ([`scenarios/EX.md`](../scenarios/EX.md)); until the slices below land they are open marks in
`scripts/scenario-open.txt`.

An exploration run points a property-based UI fuzzer at a fresh, seeded instance of a project's app for a bounded
time, keeps the violations it finds as findings and hands each new one to the owner as a task. It is a nightly
bug hunt, not a gate: the verdict of a run never blocks a merge (see [PR gate](#pr-gate-decision)).

## Verified facts about Bombadil

Source of truth: the manual at <https://antithesishq.github.io/bombadil/> (plain text:
<https://antithesishq.github.io/bombadil/browser/bombadil-manual.txt>, v0.8.1), the
[README](https://github.com/antithesishq/bombadil), and the release notes of
[v0.8.0](https://github.com/antithesishq/bombadil/releases/tag/v0.8.0). Read 2026-12-07; latest release v0.8.1
(released 04 Dec, [releases](https://github.com/antithesishq/bombadil/releases)). Every fact carries a link or
`UNVERIFIED`. The pilot pins a version and re-reads this table on every bump.

| # | Fact | Status | Source |
|---|---|---|---|
| 1a | A seed flag exists | **UNVERIFIED**: no `--seed` option and no determinism statement in the manual, README or v0.8.0 notes | [manual](https://antithesishq.github.io/bombadil/browser/bombadil-manual.txt) |
| 1b | A trace can be replayed: `bombadil browser test --reproduce=<trace> <origin>`; "best-effort, fails on divergence"; "Reproductions are not guaranteed to succeed"; needs the same options as the original run; mutually exclusive with `--time-limit` and `--exit-on-violation` | verified | manual, "Reproducing violations" and CLI reference |
| 1c | A shrunk trace: `bombadil browser shrink --headless --trace <trace> <origin>` writes a new trace file (`--output-path`, `--output-path-overwrite`) that "can be reproduced or inspected"; section is marked EXPERIMENTAL; calibration `--calibration-runs` (3), `--confirmation-runs-max` (5); needs the same options as the original run | verified (experimental) | manual, "Shrinking violations" |
| 1d | The shrunk trace replays with `--reproduce` | **UNVERIFIED**: the manual says it "can be reproduced" but gives no command for it | manual |
| 1e | Replay is deterministic enough to gate on | **UNVERIFIED** (explicitly not guaranteed, see 1b) | manual |
| 2a | A run writes one compressed binary trace file with embedded screenshots, not a directory | verified | [v0.8.0 notes](https://github.com/antithesishq/bombadil/releases/tag/v0.8.0) ("Store traces in compressed binary format"), manual |
| 2b | Trace format breaks compatibility between 0.8.x and earlier; `bombadil trace <file> --json` prints JSONL | verified | v0.8.0 notes |
| 2c | Screenshots are extracted with `bombadil trace <file> --screenshots <dir>` as `<index>.<format>` | verified | manual, CLI reference |
| 2d | `--output-path <file>`: any filename, parent must exist, refuses an existing file unless `--output-path-overwrite`; default is a unique file in the system temp dir; browser downloads go to a temp dir removed afterwards | verified | manual, v0.8.0 notes (breaking change: a file, no longer a directory) |
| 2e | Exit codes: `0` completed (including time limit), `1` other error incl. usage, `2` property violation(s); a violation wins over errored fuzz runs | verified | manual, CLI reference |
| 2f | A tool error that is not a usage error has its own exit code | **UNVERIFIED**: only `1` ("other error") is documented | manual |
| 2g | Flags: `bombadil browser test [OPTIONS] <ORIGIN> [SPECIFICATION_FILE]`; `--time-limit <n>{s,m,h,d}`; `--headless`; `--output-path`; spec = optional positional TypeScript/JavaScript file using the `@antithesishq/bombadil` npm package; also `--no-sandbox`, `--chrome-variant` (default `full`), `--width`, `--height`, `--header`, `--cookie`, `--allow-url` | verified | manual, CLI reference |
| 3a | "By default, Bombadil runs a regular Chrome or Chromium"; whether it bundles or downloads one | **UNVERIFIED** | manual |
| 3b | `chrome-headless-shell` is experimental and is not downloaded by Bombadil; put it on `PATH` or set `CHROME` | verified | manual |
| 3c | A path flag for the full Chrome build | **UNVERIFIED** (only the `CHROME` variable is documented, for headless-shell) | manual |
| 3d | Compatibility with the existing Playwright container | **UNVERIFIED**: no statement in the manual; the README lists "playwright" as a topic only | [README](https://github.com/antithesishq/bombadil) |
| 3e | Supply: npm (`@antithesishq/bombadil`), release binary `bombadil-x86_64-linux`, Nix flake `github:antithesishq/bombadil/v<version>`, Docker `antithesishq/bombadil:<version>`, GitHub Action | verified | manual, "Installation" |
| 3f | Pinning: the version in the binary URL, the Nix ref or the Docker tag; the npm example names no version | verified (no general advice) | manual, "Installation" |
| 4 | Licence MIT, "Copyright (c) 2024 Antithesis" | verified | [LICENCE](https://github.com/antithesishq/bombadil/blob/main/LICENCE) |

Consequences for the pilot: a run is **not** reproducible from a seed, so the trace is the only repro artefact and
a finding is `confirmed` only by a successful `--reproduce` (EX-14). Chromium supply is decided by the pilot, not
by Bombadil: the project's `launch` host runs a pinned Docker image or Nix package of Bombadil and the browser in
it (ADR-0012); that this works with the Playwright container stays a pilot task to prove (UNVERIFIED until then).

## Config

A project key `explore`, never under `defaults`; unknown keys are an error (`KnownFields`, embedded schema, EX-1).

```yaml
explore:
  tool: bombadil                 # the adapter; only bombadil exists, the key keeps the block tool-neutral
  specs: [explore/login.ts]      # spec files in the project checkout; empty list = the tool's default properties
  schedule: "0 2 * * *"          # cron, nightly grid on the injected Clock
  time_limit: 20m                # per run, a duration
  launch: scripts/explore-up.sh  # prints the base URL of a fresh seeded instance
  cleanup: scripts/explore-down.sh
```

| Key | Type | Default | Notes |
|---|---|---|---|
| `tool` | enum | required | `bombadil`; an unknown tool names the key, the value and the allowed ones |
| `specs` | list of repo-relative paths | `[]` | each must exist at the base head; the tool adapter maps them to its spec argument |
| `schedule` | daily cron `M H * * *` | `0 2 * * *` | a time of day; other cron forms are refused at load |
| `time_limit` | duration | `20m` | maps to the tool's time limit; hard cap `max_time_limit` |
| `launch` | command | required | argv list or one string run through `runtime.Runner` in the checkout; see below |
| `cleanup` | command | required | same form |
| `launch_timeout` | duration | `5m` | how long `launch` may take to answer |
| `deny_urls` | list of regexes | the project's `production_urls` | launch URLs matching one are refused |
| `confirm` | bool | `true` | replay a new finding on a second fresh instance |
| `keep_days` | int | `30` | days a finding's trace and screenshots are kept after `last_seen` |
| `keep_bytes` | size | `2GiB` | per-host cap for kept traces; oldest go first |
| `max_time_limit` | duration | `2h` | cap for `time_limit` (a per-project key here; a daemon-wide default is a slice-1 choice) |

The block never reads or changes `verify` or `verify_run` ([verify run](verify.md), AW-17, VF-1): those verify a
PR head, `explore` hunts bugs on the base branch. The two share one idea, a fresh instance and a fixed contract
between daemon and project script, and nothing else.

## Launch and cleanup contract

- `launch` runs in the project checkout on the project's host. It prints exactly one line on stdout, the base URL
  (`http://` or `https://`) of a fresh instance with seeded data, and exits 0 once the instance answers. Anything
  else (no line, two lines, a non-URL, a non-zero exit, no answer within `launch_timeout`) is an error,
  the run is `errored` and nothing is fuzzed (EX-3).
- The URL is checked before use against the project's `deny_urls` (regexes, defaults to the project's
  `production_urls` where the project has them) and against the loopback/private-range rule of the host: a match is
  refused with the URL, the pattern and the fix, and cleanup still runs (EX-4). Fail closed: an empty deny list
  does not turn the check off, a URL that cannot be parsed is refused.
- `cleanup` runs **always**: after a finished run, a violation, a launch error, a tool error, a timeout, a
  cancel and a daemon restart that finds a run row still `running` (EX-5, EX-17). It gets the launch's URL in
  `FANIN_EXPLORE_URL`. A cleanup failure is logged and shown in the run row, never swallowed, and never changes
  the run's verdict.
- All process calls go through `runtime.Runner` with the run's timeout; no shell string is built from the URL.

## Where it runs

On the project's host, through `runtime.Runner`, in a worker-style worktree of the base head (never the main
checkout). A project on a remote host runs launch, the tool and cleanup there; the trace stays on that host and the
result watcher of the host reports its path and size. **One explore run per host** at a time: a host lease row
(`host_locks`, key `explore:<host>`) with a TTL; a second due run waits (EX-9). Explore never takes a worker slot of
the project and counts for no PR limit ([ADR-0004](../adr/0004-active-and-parked-pr-limits.md)).

## Scheduling

- Timer row kind `explore:<project>` (one per project), armed at start and after each run, disarm and re-arm in one
  transaction, like `module:<name>` ([modules](modules.md), IM-1).
- The nightly grid comes from `schedule` on the injected `Clock`; no wall-clock reads (EX-6).
- A missed night fires **once**: a daemon that was down across several grid points fires one run on start, not one
  per missed night, then re-arms at the next grid point after now (EX-7).
- A round that died with the daemon is repeated; the run row carries the `run_id` and the repeat reuses the
  instance's cleanup, so a leftover instance is cleaned first (EX-17).
- `fanin explore run <project>` sets the timer to now; `fanin explore pause|resume <project>` stops and restarts
  the timer (EX-8). A paused project fires nothing and keeps its findings.

## Finding record

One row per finding in table `explore_findings` (next free migration at slice 1), event `explore_finding` per change:

| Field | Meaning |
|---|---|
| `id` | `<project>-explore-<fingerprint8>` |
| `project`, `run_id` | the project and the run that first saw it; `last_run_id` of the latest sighting |
| `property` | the violated property name as the tool reports it |
| `fingerprint` | sha256 over tool, property, the normalised violation message and the last normalised URL path; see below |
| `trace_path` | path of the binary trace (shrunk one if it exists), on the run's host |
| `screenshots` | paths of the screenshots extracted at the violation (`bombadil trace --screenshots`) |
| `repro_cmd` | the exact `--reproduce` command, with the pinned tool version and the options of the run |
| `status` | `new`, `confirmed` or `ignored` |
| `task_id` | the intake task created for the finding, empty while none |
| `first_seen`, `last_seen`, `seen_count` | bookkeeping |

- **Fingerprint.** Normalised means: digits, hex ids, UUIDs, timestamps and query strings are replaced by fixed
  placeholders, whitespace collapsed. The same bug reached by a different path has the same fingerprint; two
  properties never share one (EX-10).
- **Dedupe.** A violation whose fingerprint exists updates `last_seen`/`seen_count`/`last_run_id` and creates
  neither a new row nor a second task. A fingerprint with status `ignored` stays ignored (EX-11).
- **Status.** `new` on first sight. `confirmed` when `confirm` (default on) replays the trace with
  `--reproduce` on a second fresh instance and the same property fails again; a divergence leaves the finding `new`
  and says so (the tool does not promise a replay, EX-14). `ignored` only by the owner (`fanin explore ignore <id>`,
  EX-12); `confirmed` and `new` findings that stop appearing are not auto-closed.
- **Task.** A `confirmed` finding creates one intake task with the deterministic ID `<project>-explore-<fingerprint8>`
  (the dedupe of every source, [ADR-0011](../adr/0011-input-modules.md)): the task text holds the property, message, repro
  command and the redacted screenshot paths. An `ignored` finding creates none (EX-13).
- An exit code `2` is a violation, `1` is a tool error (the pilot cannot tell them apart from a bad invocation, fact
  2f): a run with exit `1` is `errored`, creates no finding and counts an adapter error; three in a row pause the
  project's explore timer and report once (EX-15).

## Redaction, retention

- **Redaction.** Nothing from a run reaches a task text, a note, the UI or a log unredacted: the same redactor as
  forge text ([FG](../scenarios/FG.md)) runs over the property message, URL and repro command, and header or cookie
  values given to the tool (`--header`, `--cookie`) are never put in `repro_cmd`, logs or events, only their
  names. Screenshots and traces may contain the page content of the seeded instance; they stay on the host, are
  never uploaded to the forge and are opened only through the owner's UI/CLI (EX-16).
- **Retention.** Traces and screenshots of a run with no finding are deleted at the end of the run. Those of a
  finding are kept `keep_days` (default 30) after `last_seen`, and the oldest go first above
  `keep_bytes` (default 2 GiB per host). The finding row stays after its files are gone and says so.
  Deletion uses the sweep of [worktree and log sweep](../scenarios/SW.md) and is atomic per run directory (EX-18).

## PR-gate decision

**Not allowed.** An explore run is nightly only; no PR head runs one and no explore result is a gate cause. Why:

1. A fixed seed does not exist (fact 1a, UNVERIFIED) and replay is explicitly "not guaranteed" (1b, 1e). A gate
   needs the same verdict twice for the same head; a gate that can be red on one run and green on the next is the
   flaky check the owner rule forbids.
2. A run is bounded by time, not by coverage; its red/green says nothing about this head.
3. Shrinking is experimental (1c) and the shrunk replay is unverified (1d).

Re-decision rule: the gate may be reconsidered only after a pilot record shows `--reproduce` succeeding on the same
trace in at least 95 % of 50 consecutive replays on real findings, and the tool documents a seed or equivalent. That
needs a new ADR; until then EX-19 holds.

## Alignment with the verify stage

[`verify_run`](verify.md) (issue #176, ADR-0005) is on origin/main, so this spec aligns with it rather than assuming:
`explore` is a separate project key with its own timer and rows; it adds no `VerifyRun` status, no doctor row of
`verify-*` and no gate cause. The doctor gets its own rows (`explore-launch`, `explore-tool`, `explore-host`,
EX-20) in the shape of `verify-skill` and `verify-host`. If a later task feeds findings into a PR's verify evidence,
it does so through the evidence the verify agent reads, never through the gate.

## Built so far (`internal/explore`)

- `Runner.Run` takes the per-host lock (in memory, one run per host; the `host_locks` row with a TTL is not built),
  records the run, launches, checks the URL (http(s) with a host, `deny_urls`), runs the pinned tool, always runs
  cleanup on a context that survives a cancel, reads violations with `bombadil trace --json` (JSONL lines of
  `type: violation` with `property`, `message`, `url`; UNVERIFIED against the real tool) and records findings.
  Exit 2 with no readable violation is `errored`, never a pass. The run row's reason carries a cleanup failure.
- Run directories: `<state>/explore/<project>/run-<id>`, built as `.run-<id>.tmp` and renamed in; removed at once
  when the run made no new finding; findings' directories are pruned by `keep_days` and `keep_bytes` per project.
- `Scheduler` arms `explore:<project>` on the daily grid and fires missed nights once. The run uses the project's
  `path` as its directory, not yet a worktree of the base head.

## Slices

| # | Slice | Scenarios |
|---|---|---|
| 1 | Config block, schema, `config effective`, doctor rows | EX-1, EX-2, EX-20 |
| 2 | Launch/cleanup runner with URL checks | EX-3, EX-4, EX-5 |
| 3 | Timer `explore:<project>`, host lease, CLI | EX-6 to EX-9, EX-17 |
| 4 | Bombadil adapter, finding record, dedupe, confirm | EX-10 to EX-15 |
| 5 | Redaction, retention, stats | EX-16, EX-18, EX-21 to EX-24 |
| – | Invariant: no PR gate | EX-19 |

## Coverage gaps today

EX-1 has a test; EX-2 to EX-24 have none and each is an open mark in `scripts/scenario-open.txt` and is removed with the slice
that tests it. Open pilot questions that are no scenario yet: Chromium inside the Playwright container (3d), the
real exit code of a tool error (2f), and the replay rate that decides the gate rule.
