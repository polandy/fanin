## Build version

The version and commit a build carries and where they show.

**BV-1**
- `make build` stamps `internal/version` from `git describe`. `fanin version`, `fanind`'s start log line,
  `GET /api/v1/health` (`version`), `GET /api/v1/snapshot` (`version`) and the metric `fanin_build_info{version}`
  (value 1) all carry it.
- Source: —. Test: `internal/version/version_test.go`, `internal/api/api_test.go`, `internal/metrics/metrics_test.go`,
  `cmd/fanin/main_test.go`. Mark: CHANGES (new).

**BV-2**
- The build carries its commit (`make build` stamps it, else the VCS data of `go build`, else `unknown`).
  `GET /api/v1/health` and `GET /api/v1/snapshot` (`commit`), `fanin status` (first line `fanind <version>
  (<commit>)`) and the metric `fanin_build_info{version,commit}` report it.
- Source: —. Test: `internal/version/version_test.go`, `internal/api/api_test.go`,
  `internal/metrics/loop_test.go`, `cmd/fanin/cmd_status_test.go`. Mark: CHANGES (new).
