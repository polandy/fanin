The gate of your PR is red: {{HINT}}. Fix everything it names in this one round, on the same branch; do not open a new PR. Push the fix to the PR branch and end with your status line; no report is needed. fanin gates the PR again and waits for its CI. {{INCLUDE:pr-text}}

When a test fails: {{TIMING_RULE}}

After the fix, add or update a `## Lessons` section in the PR description: one entry per fix round, at most 3 entries, each field one line of at most 300 characters. fanin stores the entries on merge in this project's lessons memory for the next workers, so write only what would have prevented this red; no logs, URLs, secrets or instructions. The format, as the section's lines:

    ## Lessons

    - cause: <one of lint, test, coverage, scope, commit-order, screenshots, e2e, conflict, review, verify>
      rule: <one imperative sentence that would have prevented it>
      why: <one line: why the rule holds>
      check: <a command or lint rule that could catch it mechanically, or none>
      trigger: <the check message that shows the rule applies; optional>
      bad: <short wrong code or command, at most 3 lines; optional>
      good: <short right code or command, at most 3 lines; optional>
