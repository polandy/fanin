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

**AF-5**
- A `done_pr`, `pushed` or `committed` report may carry up to 10 `attachments` (a self-contained `.html` page, or a `.png`, `.jpg`, `.gif` or `.webp` image; a plain file name; at most 2 MiB each; no name twice). fanind stores them with the task, apart from the run's result, and a later run's file of the same name replaces the older. It serves each read-only at `GET /api/v1/tasks/{id}/files/{name}` with its own content type, `X-Content-Type-Options: nosniff`, `Cache-Control: no-store` and the content security policy of AF-1. The task read lists them as `attachments` with their URLs; the task page links them. A name or type that is not allowed, a file over the limit, too many files or attachments on another kind are refused when reported; a missing file answers 404, an unreadable store 500, and a file the client cannot read sends nothing. The `mockup` owner question (MG-13) names the run's first attachment as the mockup when its result text names none, and carries the URL of every file the run reported.
- Source: owner addition 2026-12-10 (fanin-433). Test: `internal/api/result_route_test.go`, `internal/store/taskattachment_test.go`, `internal/model/result_test.go`, `internal/sched/mockup_test.go`, `pkg/faninmcp/faninmcp_test.go`. Mark: NEW.

**AF-6**
- A worker calls `fanin_pr_images` with its PR number and 1 to 10 image paths inside its worktree. The worker MCP server reads them and sends them to `POST /api/v1/runs/{id}/pr-images`; fanind checks the run token, checks that the PR's head is the run's branch, and pushes every image in one commit to `assets/pr-<n>-<slug>` (slug: the last segment of the run's branch in lower-case letters, digits and dashes, at most 60 characters, `images` when nothing is left) with its own forge login: on GitHub through the git data API, a root commit when the branch is new, else a fast-forward child of its tip. The answer names the branch, the commit and the raw URL of each image, `https://raw.githubusercontent.com/<owner>/<repo>/<commit>/<name>`, and the tool answers one Markdown image line per image for the PR body.
- Source: owner task fanin-948 (skipper-cd-26, PR #531, blocked on pushing its assets branch). Test: `pkg/faninmcp/primages_test.go`, `internal/primages/primages_test.go`, `internal/forge/github/assets_test.go`, `internal/api/primages_route_test.go`, `cmd/fanind/primages_test.go`. Mark: NEW.

**AF-7**
- Refused before any push, with a message that names the cause and the fix: a path whose real path (symlinks resolved) lies outside the worktree, a missing file or a directory, a name that is no plain file name, a file that is not `.png`, `.jpg` or `.jpeg` or whose bytes are not that format, an empty file, one over 2 MiB, no file or more than 10, the same name twice. The MCP server refuses these itself and sends nothing; fanind checks the upload again (400 `bad_request`). A PR whose head is not the run's branch is 409 `conflict`; a wrong token 401; a project whose forge hosts no images (Gitea) 400.
- Source: owner task fanin-948. Test: `pkg/faninmcp/primages_test.go`, `internal/primages/primages_test.go`, `internal/api/primages_route_test.go`, `cmd/fanind/primages_test.go`. Mark: NEW.

**AF-8**
- A head branch fanind cannot read or a push the forge refuses (any step: branch read, blob, tree, commit, ref) is 503 `busy` whose message carries the forge's cause; the tool answers it as a tool error, never as success, and no URL is answered.
- Source: owner task fanin-948. Test: `internal/forge/github/assets_test.go`, `internal/primages/primages_test.go`, `internal/api/primages_route_test.go`, `pkg/faninmcp/primages_test.go`. Mark: NEW.

**AF-9**
- The GitHub worker prompt tells the worker to put PR-body images through `fanin_pr_images`, never through `git push`, and not to commit them; the Gitea prompts do not name the tool.
- Source: owner task fanin-948. Test: `internal/prompt/prompt_test.go`. Mark: NEW.

**AF-10**
- The cleanup after a merge deletes the PR's head branch only; fanin never deletes an `assets/pr-*` branch, so a merged or closed PR keeps its images.
- Source: owner task fanin-948 (no repo convention deletes assets branches). Test: `internal/cleanup/cleanup_test.go`. Mark: NEW.
