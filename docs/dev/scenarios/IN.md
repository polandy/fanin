## 19. Intake sources

Webhooks, cron and the release webhook queue the same `intake.TaskRequest` as the CLI ([spec](spec/intake.md)).

**IN-1**
- A delivery to `POST /api/v1/webhooks/<name>` without the HMAC-SHA256 signature of its secret, or with a wrong
  one, is 401 and queues nothing. An unknown name is 404. The route needs no owner token, and a webhook delivery
  to a command endpoint is refused. An unset secret stops the start.
- Source: —. Test: `internal/api/webhook_routes_test.go`, `internal/intake/webhook_test.go`, `cmd/fanind/intake_test.go`. Mark: CHANGES (C-LOOP).

**IN-2**
- Forge webhook: an issue that carries the configured label queues one owner task `<project>-issue-<n>`; a
  redelivery queues nothing more. Other events and issues without the label are ignored.
- Source: —. Test: `internal/intake/webhook_test.go`, `cmd/fanind/intake_test.go`. Mark: CHANGES (C-LOOP).

**IN-3**
- Alert webhook: a firing Alertmanager group queues one analysis; a repeat of the same group and start queues
  nothing more; a resolved group is ignored.
- Source: —. Test: `internal/intake/webhook_test.go`. Mark: CHANGES (C-LOOP).

**IN-4**
- Cron: each entry is a `timers` row; every due queues its task exactly once, also across a restart, and arms
  the next due.
- Source: —. Test: `internal/intake/cron_test.go`. Mark: CHANGES (C-LOCK).

**IN-5**
- Release webhook: a published GitHub release starts DR-1 for the webhook's project; any other event or action is
  ignored.
- Source: `deploy-release.sh`. Test: `internal/intake/webhook_test.go`. Mark: CHANGES (C-LOOP).

**IN-6**
- Given: a task text (`task add`, `task import`) that says it needs another task ("Needs slice N (<title>) on main",
  "after <id>"), and that task is open in the same project but not in `--after`.
- Then: the add is refused with a usage error that names the open task and the `--after` flag; nothing is queued.
  With the edge given, a done predecessor or another project's task, the task is queued.
- Source: owner task fanin-721 (2026-12-07; TUI slices queued without `after` started at once and asked the owner).
  Test: `internal/intake/intake_test.go`, `internal/model/predecessor_test.go`. Mark: CHANGES (new).
