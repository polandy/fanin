---
name: web-ui-api
paths:
  - "internal/api/**"
---
# Daemon API and web UI

fanind's HTTP API and the static web UI under `/ui/` that the owner reads the board in.

## Sub-features

- Pipeline page (`#pipeline`): one block per project.
- Needs-you page (`#needs`): open owner questions.
- Task page (`#task/<id>`).
- Health and wait endpoints (`/api/v1/health`, `/api/v1/wait`).

## How to get to it (user POV)

The owner opens `/ui/#pipeline` on the daemon's address behind the reverse proxy that sets `Remote-User`.

## Driving it with Playwright

Preconditions: Launch and Doctor passed; Docker can run `mcr.microsoft.com/playwright:v1.65.1-noble`.

- `helpers/shot.sh web-ui pipeline pipeline demo` opens `/ui/#pipeline` as `Remote-User: verify`, waits for the text
  `demo`, and saves `$EVIDENCE_DIR/web-ui/pipeline.png` and `pipeline.txt`.
- `helpers/shot.sh <feature> <name> needs '<question text>'` does the same for `#needs`.
- `helpers/snapshot-store.sh` saves `GET /api/v1/tasks` and `/api/v1/events` into `$EVIDENCE_DIR/store/`.

## Gotchas

- The route is `/ui/#<route>`, with the hash; `/ui/pipeline` is a 404.
- API reads need auth: Launch sets `trusted_proxy` for the IPv6 loopback, so the browser driver sends `Remote-User` itself.
- A missing text is a timeout of 20 s; the driver keeps `<name>-failed.png` and `.txt` for diagnosis.
