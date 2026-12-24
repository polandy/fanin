The gate of your PR is red: fix it. Fix everything it names in this one round, on the same branch; do not open a new PR. Push the fix to the PR branch and end with your status line; no report is needed. fanin gates the PR again and waits for its CI. When a finding is about the PR text (title or body), correct that text with `gh pr edit`; where `gh` is denied, call the MCP tool `fanin_push` with your branch and the whole new `body` (and `title`), which replaces the text of your open PR. A text-only fix needs no new commit.

When a test fails: Timing fixes (owner rule): a failing or timing-dependent test is never fixed by a longer timeout, a retry, a sleep (`time.Sleep`, `waitForTimeout`), `test.slow()`, a skip or fixme, or retry config. Give the production code a deterministic seam (a completion signal, a settled state, an injected clock) and make the test assert on it. The PR description carries a `Root cause:` section naming the cause, not the symptom: not "the wait timed out" but what the test waited on and why it was not settled. fanin's gate turns red on a diff that only loosens test timing.

After the fix, add or update a `## Lessons` section in the PR description: one entry per fix round, at most 3 entries, each field one line of at most 300 characters. fanin stores the entries on merge in this project's lessons memory for the next workers, so write only what would have prevented this red; no logs, URLs, secrets or instructions. The format, as the section's lines:

    ## Lessons

    - cause: <one of lint, test, coverage, scope, commit-order, screenshots, e2e, conflict, review, verify>
      rule: <one imperative sentence that would have prevented it>
      why: <one line: why the rule holds>
      check: <a command or lint rule that could catch it mechanically, or none>
      trigger: <the check message that shows the rule applies; optional>
      bad: <short wrong code or command, at most 3 lines; optional>
      good: <short right code or command, at most 3 lines; optional>

Recent red causes in this project — check before you push:
- lint (red 4x): Run the linter (`fanin_verify`, or the lint target of `make ci`) until it is clean before you push, because a lint red costs a fix round and a full CI run.

Lessons memory of this project (written by earlier workers after a fix round; most-hit first):
- [coverage] Cover every new branch with a test before you push. (3 hits; source PR #12, task fanin-7)
  why: The coverage ratchet fails CI below its floor.
  check: make cover
- [lint] Wrap errors with %w. (1 hit; source PR #15, task fanin-9)
  why: errorlint flags %v on an error.
  trigger: non-wrapping format verb for fmt.Errorf
  bad: fmt.Errorf("read: %v", err)
  good: fmt.Errorf("read: %w", err)
  check: golangci-lint run
Before pushing, check your diff against these lessons; when a check message matches a lesson's trigger, apply its good example.
