The gate of your PR is red: fix it. Fix everything it names in this one round, on the same branch; do not open a new PR. Push the fix to the PR branch and end with your status line; no report is needed. fanin gates the PR again and waits for its CI.

Recent red causes in this project — check before you push:
- lint (red 4x): Run the linter (`fanin_verify`, or the lint target of `make ci`) until it is clean before you push, because a lint red costs a fix round and a full CI run.
- commit-order (red 2x): Commit the failing test as its own `test:` commit before the fix, because CI checks the test-first commit order.
