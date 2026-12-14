The gate of your PR is red: fix it. Fix everything it names in this one round, on the same branch; do not open a new PR. Push the fix to the PR branch and end with your status line; no report is needed. fanin gates the PR again and waits for its CI.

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
- commit-order (red 2x): Commit the failing test as its own `test:` commit before the fix, because CI checks the test-first commit order.
