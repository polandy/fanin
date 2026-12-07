## 50. Analysis file result

An analysis ends in a browser-viewable file that fanind stores and serves, never in a repo ([operation](../../user/operation.md#analysis-results), [worker contract](../spec/worker-contract.md)). Owner decision 2026-12-07.

**AF-1**
- A `file` report carries the result file's name and body (`.html`, or `.md` as the fallback, at most 2 MiB). fanind stores the body with the task, apart from the run's result, and serves it read-only at `GET /api/v1/tasks/{id}/result` as `text/html; charset=utf-8` with `X-Content-Type-Options: nosniff`, `Cache-Control: no-store` and a content security policy that allows no script and no network and sandboxes the page. A Markdown file is rendered to escaped HTML first. A task without a file answers 404. The task read carries `result_url` once a file is stored; the task page links it.
- Source: —. Test: `internal/api/result_route_test.go`, `internal/store/taskfile_test.go`, `pkg/faninmcp/faninmcp_test.go`. Mark: CHANGES (owner decision: reports never go into a repo).

**AF-2**
- An analysis run that reports `issue` is a contract violation: the task goes to `needs_owner` with a detail that names it, never `done`. One that reports `done_pr` is logged as a violation; its PR already exists, so it stays gated for the owner's go and never ends `done` by itself.
- Source: —. Test: `internal/sched/analysis_file_test.go`. Mark: CHANGES (owner decision).

**AF-3**
- An analysis run that reports `file` ends `done` only while fanind holds the stored file of that run; a missing file moves the task to `needs_owner`, the pane stays open. An ended analysis notifies the owner with the link to the result.
- Source: —. Test: `internal/sched/analysis_file_test.go`. Mark: CHANGES (owner decision).

**AF-4**
- The analysis prompts tell the worker to write one self-contained HTML file outside the repo, report it as kind `file`, and to open no PR, issue, branch or commit.
- Source: —. Test: `internal/prompt/prompt_test.go`. Mark: CHANGES (owner decision).
