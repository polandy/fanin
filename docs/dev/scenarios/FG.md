## 24. Forge redaction

**FG-1**
- Every PR title and body, comment and review text, and commit status description fanin posts to a forge passes a
  filter first: absolute paths (two segments or more), `~/` paths, `file://` URLs and private IPv4 addresses
  (10/8, 172.16/12, 192.168/16, 127/8, 169.254/16) become `<path>`, `<home>`, `<file-url>` and `<private-ip>`;
  configured `redaction.hosts` become `<host>`; `redaction.patterns` run last. http(s) links, relative paths and
  public addresses stay. A pattern that does not compile is a config error naming its key. A client built without a
  filter uses the built-in one.
- Source: —. Test: `internal/forge/scrub_test.go`, `internal/forge/github/write_test.go`,
  `internal/forge/gitea/write_test.go`, `internal/config/config_test.go`, `cmd/fanind/main_test.go`.
  Mark: CHANGES (new).
