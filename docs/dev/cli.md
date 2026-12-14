# fanin CLI: adding a subcommand

`cmd/fanin/main.go` parses the global flags (`--config`, `--daemon-url`, `--token`, falling back to
`FANIN_CONFIG`, `FANIN_URL`, `FANIN_TOKEN`) and dispatches to the registered subcommand. It is never edited to add
a subcommand.

Owner commands that only post to the daemon (`fanin go`, `fanin config reload`, ...) call the Go client
(`internal/api/client`) through `daemonClient` and print the ack's detail; a `*client.Error` becomes exit 1 with
the server's message.

To add one, create `cmd/fanin/cmd_<name>.go` with an `init()` that calls `register(Command{...})`
(see `cmd_version.go`). Return `cli.Usagef(...)` for bad arguments (exit 2) and any other error for a failure
(exit 1); exit codes are constants in `internal/cli`. A bad flag or unknown subcommand is a usage error before
anything runs (PK-7). Use only the stdlib `flag` package.

## Verify views

`fanin verify status [project] [--json]` and `fanin verify show <task> [--json]` (`cmd/fanin/cmd_verify.go`) read the
verify API through `internal/api/client` (`VerifyProject`, `VerifyHistory`, `VerifyTask`) and format it with
`internal/render` (`VerifyStatus`, `VerifyShow`), which take wire types and a `now` so they are pure. The command's
`verifyClock` dates the ages. Golden files: `cmd/fanin/testdata/verify-*.golden` (VF-54, VF-55); `-update` rewrites them.

Status line: `feature  verdict head age strip [REGRESSION]`; the strip is the newest six driven runs, oldest first
(`p` pass, `f` fail, `?` other, `.` none). A feature never verified reads `never` and calls no history. The last line
holds the gap counts. `--json` prints the wire types; status adds a `history` map keyed by feature.
