# Placement spec: hosts, labels, needs

Status: the config side is built. A task's first start goes to the first host of its project's list, and the task then
keeps it ([kept host](kept-host.md)); choosing among the hosts is not built ([concept](../concepts/load-placement.md)). Scenarios: [`LD`](../scenarios/LD-load-placement.md).

## Hosts of a project

`hosts` lists the hosts a project may use ([config](config.md#project-settings)); `host: a` means `[a]`. The first is
the home, where a task's first start goes. `path` and `worktree_dir` are the same on every host.

## Labels

A host has labels, like the `runs-on` of a CI runner. `os:<goos>` and `arch:<goarch>` are reserved for labels the
probe will measure; measuring is not built, so no host has them yet. A need may name one, but it may not be written
as a label (rule `label-name`). Every other label (`[a-z0-9][a-z0-9_.-]*`, at most 63
characters) is the owner's statement: `hosts.<name>.labels` in `hosts.yaml`, `local_labels` in `fanin.yaml` for
`local`.

## Needs

A task's needs are the union of its own needs (none until `task add` takes them), the project's `needs` and the
needs of every `needs_rules` entry whose label the task carries (`config.Project.TaskNeeds`).

Today needs are only checked when the config is loaded. No start is filtered by them: every task's first run
starts on the home, whether or not the home states its needs. When choosing a host is built, a host is allowed for a task only when it
has every needed label, a hard filter that no priority, fix lane or start now passes, and a task without needs may
start on every host of its project.

Needs that no host of the list can meet are refused, naming the project, the missing label and the fix (rule
`needs-unmet`). At config load one host must state every label of the project's `needs`, alone and together with
each rule's needs. `os:` and `arch:` needs are never judged at load: only a reading can tell, and there is none yet.

## Not in this concept

- A `prefers` list on a task (labels a host should have but need not): `needs` is meant as a hard filter.
