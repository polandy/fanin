# fanin CLI: adding a subcommand

`cmd/fanin/main.go` parses the global flags (`--config`, `--daemon-url`, `--token`, falling back to
`FANIN_CONFIG`, `FANIN_URL`, `FANIN_TOKEN`) and dispatches to the registered subcommand. It is never edited to add
a subcommand.

Owner commands that only post to the daemon (`fanin go`, `fanin config reload`, ...) call the Go client
(`internal/api/client`) through `daemonClient` and print the ack's detail; a `*client.Error` becomes exit 1 with
the server's message.

`fanin go` and `fanin task cancel` call `RequestGoAs` and `RequestCancelAs` and print `client.PendingLine` with the
two commands that answer it (OA-76). `fanin confirm <id>` and `fanin deny <id>` (`cmd/fanin/cmd_confirm.go`) and the
`--confirm` flag of go and cancel build a second client with the confirm token from `FANIN_CONFIRM_TOKEN`
(`confirmClient`); unset, they return a usage error that names the variable and the fix before any request (OA-77).
`--confirm` requests, then approves with that client; a failed approval names the still pending id. The global
`--token` never carries the confirm token. Tests: `cmd/fanin/cmd_confirm_test.go` (a fake daemon that records
method, path and token per request).

To add one, create `cmd/fanin/cmd_<name>.go` with an `init()` that calls `register(Command{...})`
(see `cmd_version.go`). Return `cli.Usagef(...)` for bad arguments (exit 2) and any other error for a failure
(exit 1); exit codes are constants in `internal/cli`. A bad flag or unknown subcommand is a usage error before
anything runs (PK-7). Use only the stdlib `flag` package.

## After entries

`fanin task add --after`, `fanin task edit --after` and the `|after=` segment of a `fanin task import` line take
`<id>`, `<id>@started`, `<id>@merged` or `<id>@verified`. Add and edit send the entry as typed and the daemon parses it
(`model.ParseAfterEntry`); an import parses it while reading the file (`intake.ChainRequests`), so a bad entry is a usage
error before any request (CH-99, CH-100). The levels are in [intake](spec/intake.md#cli).

## Verify views

`fanin verify status [project] [--json]` and `fanin verify show <task> [--json]` (`cmd/fanin/cmd_verify.go`) read the
verify API through `internal/api/client` (`VerifyProject`, `VerifyHistory`, `VerifyTask`) and format it with
`internal/render` (`VerifyStatus`, `VerifyShow`), which take wire types and a `now` so they are pure. The command's
`verifyClock` dates the ages. Golden files: `cmd/fanin/testdata/verify-*.golden` (VF-54, VF-55); `-update` rewrites them.

Status line: `feature  verdict head age strip [REGRESSION]`; the strip is the newest six driven runs, oldest first
(`p` pass, `f` fail, `?` other, `.` none). A feature never verified reads `never` and calls no history. The last line
holds the gap counts. `--json` prints the wire types; status adds a `history` map keyed by feature.
