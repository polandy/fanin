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

## Coverage gaps today

Only the config key is built. Open: FV-3 to FV-11 (parsers, runner, gate cause, task, guards).

## Create skill

fanin embeds `create-formal-verification-skill` (`internal/skills/create-formal-verification-skill/SKILL.md`,
`go:embed`) and the scheduler provisions it next to `create-verify-skill` into the worktree of each `verify-init` run.
It tells a worker to pick the strongest target, let the question pick the tool, verify the property once, generate
`.claude/skills/formal-verify-<area>/` in the layout above and prove it with a scratch break that is caught and
dropped (VF-53).
