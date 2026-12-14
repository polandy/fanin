# Formal verification

Status: design only; built are the `formal_verify` config key (FV-1, FV-2) and the `coverage.md` parser with
area selection and staleness (`internal/verify/formal`, FV-3). Decision:
[ADR-0013](../adr/0013-formal-verification-skills.md). Scenarios: FV-1 to FV-11
([`scenarios/FV.md`](../scenarios/FV.md)); the unbuilt ones are open marks in `scripts/scenario-open.txt`.

A project may check chosen properties of its code with a model checker, a verifier or a proof, within stated bounds.
A fresh agent runs the area's skill against a PR head; the verdict goes to the gate. It follows the shape of the
[verify run](verify.md) and is separate from it.

## Skill layout

Per area, in the project's repo on the base branch:

```
.claude/skills/formal-verify-<area>/
  SKILL.md       how to run the area's checks and write the result
  coverage.md    one property per YAML frontmatter document, then notes
```

`coverage.md` holds one frontmatter block per property:

| Key | Notes |
|---|---|
| `property` | short identifier, unique in the area |
| `statement` | the property in plain language |
| `harm` | what goes wrong in production if it fails |
| `tool` | `tla`, `verifier`, `proof` or `generated` |
| `tool_version` | the pinned version the command needs |
| `command` | the command that checks it, run from the repo root |
| `bounds` | the limits of the check (sizes, depth, steps); a pass holds only inside them |
| `assumptions` | what the model takes as given |
| `files` | code files the model stands for |
| `functions` | functions in those files the model stands for |
| `sync_commit` | commit at which a run last confirmed that the model matches the code |

All keys are required. An unknown key, an unknown `tool` or a missing key is an error that names the key and the
file (FV-3).

## Result

The run writes a `formal` section into its `result.json`, one entry per area:

```json
{"formal": {"<area>": {"outcome": "violation", "counterexample": ["step 1", "step 2"]}}}
```

| Outcome | Meaning |
|---|---|
| `pass` | every property holds within its bounds and the model matches the code |
| `violation` | the code breaks a property; `counterexample` lists the short steps that reach it |
| `model_error` | the model is wrong or no longer checks (does not run, contradicts the code it cites) |
| `stale` | code in `files`/`functions` changed after `sync_commit` and the run could not confirm the model |
| `skill_broken` | the skill itself failed (tool missing, crash, timeout), not the model or the code |

`counterexample` is a list of short strings, present for `violation`, empty otherwise. An unknown outcome, an unknown
field or a `violation` without a counterexample is unreadable (FV-4).

## Gate

| Outcome | Gate |
|---|---|
| `pass` | green |
| `violation` | red; the failure carries the counterexample and the worker is nudged with it (FV-5) |
| `model_error`, `stale` | fanind opens the task `maintain-formal-verification` for the area; the merge is blocked with cause `formal_maintenance` until that task's PR is merged (FV-6) |
| `skill_broken` | not a verdict; the owner is asked, as for the verify run |
| unreadable, missing, unparseable | fails closed: an error, never a verdict (FV-7) |

A run past `formal_verify.timeout` is killed and is `skill_broken` with that reason (FV-10).

## Stored results and API

Each run's per-area result is stored in `formal_results` (migration 0084): run, area, project, outcome, tool, tool
version, bounds, counterexample JSON, state graph JSON, sync commit, head sha and `checked_at` (the store's clock).
Counterexample JSON is capped at `model.FormalCounterexampleMax` (64 KiB) and state graph JSON at
`model.FormalStateGraphMax` (256 KiB); data over a cap is refused with an error naming the cap (FV-12). The graph is
`{"nodes": [{id, label}], "edges": [{from, to, label}]}`.

| Route | Answer |
|---|---|
| `GET /api/v1/projects/{p}/formal` | the coverage properties of the base branch (statement, harm, tool and version, bounds, coverage files and functions, sync commit) with the latest stored outcome of their area; `stale` is true when that outcome is `stale` |
| `GET /api/v1/runs/{id}/formal` | the run's results with counterexample steps and state graph |

An unknown project or a run without results is 404; an unreadable store, coverage file or stored JSON is 500
(FV-13). The web UI draws both routes ([ui.md](ui.md), FV-14 to FV-16). Nothing writes results yet; the run's `result.json` parser (FV-4) will.

## Sync commit

`sync_commit` moves forward only in a run that confirmed the model matches the code, and only through the
maintenance task's PR or the setup PR. fanind never edits it, and a diff that moves it without a confirming run is
refused (FV-8).

## Bootstrap exemption

A PR whose changed files all lie under `.claude/skills/formal-verify-*/` is not verified, as with `verify-*`: the
skill it changes would verify itself. The status is success with the description `bootstrap` (FV-9).

## Rules for the agent and the maintenance task

- Findings stay findings: a violation is reported, never fixed by editing the property or the model.
- Never weaken a property or a model (a looser statement, extra assumptions, a dropped property) to get a
  pass; a change that does is refused (FV-11).
- Honest scope: `bounds` and `assumptions` say what a pass covers, and the report says what it does not.
- Every model element cites code through `files` and `functions`; an uncited element is a defect.

## Config

```yaml
formal_verify:
  timeout: 20m   # default 20m
```

A project key only, never under `defaults`; an unknown key is an error naming the key (FV-2). The block has its
defaults even when absent, and `config effective` prints it. Go: `config.Project.FormalVerify`; the defaults come
from `project.schema.json`.

## Targets

The first target is the gate loop (area `gate-loop`, the reconcile loop around `fireGate`): it is the loop that has
already misbehaved in production, and a bounded model of it needs no more than a timer, a run and a worker.

### Gate loop liveness

Property `gate_loop_liveness`:

```
gating => eventually (gate read or state change or open question)
```

While a run is `gating`, every fair execution reaches a gate read, a state change of the run, or an open owner
question. A reconcile pass that does none of the three and runs again is a violation, however often it runs.

- Fairness: weak fairness of the timer (`WF(Tick)`): a continuously enabled tick fires eventually. No fairness on
  the worker, the forge or the owner; they may stay silent.
- Environment: a worker reports 0..2 results per run (none, one, or a second that replaces the first). Results may
  arrive at any point, including between two ticks and during `gating`.
- Bounds: one run, at most 2 results, a tick bound large enough to repeat any state once; the pass holds only inside
  them.
- Files and functions: cited per element through `files` and `functions` as for every property (the reconcile pass
  and `fireGate`).

### Counterexample fixture

The observed loop is the fixture the model must reject, kept as a named trace beside `coverage.md`; a model that
passes it is wrong (`model_error`):

1. The worker reports a result; the run records `done_pr` and enters `gating`.
2. A second result arrives and overwrites `done_pr`.
3. `fireGate` finds nothing to do for the new `done_pr` and is a no-op: no gate read, no state change, no question.
4. The reconcile pass runs again on the next tick, finds the run still `gating` and repeats step 3, unbounded.

The fix the model must accept: a pass in `gating` either reads the gate, changes the run's state or opens a question
within a bounded number of ticks.

## Coverage gaps today

Only the config key is built. Open: FV-3 to FV-11 (parsers, runner, gate cause, task, guards).

## Create skill

fanin embeds `create-formal-verification-skill` (`internal/skills/create-formal-verification-skill/SKILL.md`,
`go:embed`) and the scheduler provisions it next to `create-verify-skill` into the worktree of each `verify-init` run.
It tells a worker to pick the strongest target, let the question pick the tool, verify the property once, generate
`.claude/skills/formal-verify-<area>/` in the layout above and prove it with a scratch break that is caught and
dropped (VF-53).
