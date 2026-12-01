# ADR-0003: Workers run in terminals hosted by hc, behind fanin's own terminal interface

Status: accepted (owner decision 2026-12-01)

## Context

The owner wants to watch, prompt, answer, stop and take over workers from fanin's web UI and TUI. Workers must
survive a `fanind` restart and run on other hosts. Status must not come from pane text. Today workers run in herdr
panes; fanin polls `agent get` and reads the pane ([D2](../concept.md#d2-herdr-first-behind-a-workerruntime-interface)).
An hc (herdr-core) adapter exists beside it, off by default ([`runtime-hc.md`](../spec/runtime-hc.md)). Both herdr
and hc are young tools from one vendor.

## Options

- **A. hc under fanind.** Each worker runs in an hc terminal; fanind is hc's only client and proxies screen,
  keys and prompts. hc already holds terminals across its own restart, encodes keys for the program's keyboard
  modes, emulates the screen and reaches other hosts. Costs one external binary per host at version 0.1.x.
- **B. herdr only.** No new work, but state comes from a 30 s poll and a pane fingerprint, and herdr is a
  workspace manager with its own UI that cannot be hidden behind fanind.
- **C. A fanin-native PTY runtime.** No runtime dependency, but it rebuilds hc: a holder process per terminal,
  adoption after restart, key encoding, resize rules, a VT emulator and a remote transport. Its tests need real
  PTYs, which run only under `-tags integration`.
- **D. Headless workers for normal runs.** The cleanest status, but no live takeover, one adapter and UI per
  agent protocol, and still a holder process to survive a restart.
- **E. D plus a terminal for takeover.** Two runtimes for one task, and the cost of C and D together.

## Decision

A.

1. Every interactive worker runs in one terminal. A terminal is the common interface of all agent CLIs and the only
   one that allows a takeover of the running session.
2. `internal/runtime` defines the terminal backend as an interface in fanin's words: start, get, events, screen,
   send, keys, attach, kill. hc is its first implementation. No package outside the adapter names hc.
3. `fanind` is the only client of hc. UI, TUI and CLI reach a worker's terminal through fanind's API, with the
   owner token and fanin's event log. hc's own UI is not part of the product.
4. The worker's state comes from the program's OSC 7501 reports, its result from `fanin_report`, its questions
   from `fanin_ask`. Screen text is read only where the program reports nothing (trust dialog, permission options,
   background footer), and each such read is a named exception in the spec.
5. Short runs without an owner (picker, review, plan, triage) stay headless.
6. herdr stays the default until every worker kind runs under hc; then its adapter is removed.

## Consequences

- fanin depends on one external binary per host. It is pinned by version and protocol generation, checked by
  `fanin doctor`, and updated only by the owner.
- fanin builds no PTY handling, VT emulator or remote transport.
- If hc is abandoned, changes its licence or breaks its protocol without a path, a fanin-native backend (C) is
  written behind the same interface. The interface bounds that work.
- The UI offers a terminal only for runs whose backend can stream one; herdr and headless runs show the stored
  tail.
- opencode under hc is unproven; herdr stays until a spike shows it works.
- The steps to get there are the worker runtime migration in [`concept.md`](../concept.md#worker-runtime-adr-0003).
- What the owner sees and does with a running agent (list, screen, prompt, dialogs, stop, kill, takeover, attach,
  TUI) is [`spec/agent-ui.md`](../spec/agent-ui.md).
