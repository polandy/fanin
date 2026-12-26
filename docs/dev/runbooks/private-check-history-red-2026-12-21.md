# private-check-history red on main, 2026-12-21

`make private-check-history` (`scripts/check-private-data.sh --history`) scans every remote ref, not only `main`.
It went red on commit `4952f2caf`, which adds a real host address to `cmd/fanind/push_test.go` and
`internal/sched/push_branch_test.go`. That commit exists only on `origin/wip/fanin-875-rh-deliver`; `main` is clean.

- Cause: another task's wip branch, not a code defect on `main`.
- Fix: the red clears once that branch leaves origin (merge or deletion); its tests move to a placeholder host
  (`example.invalid`) in their own task.
- Check: the script itself names, under the hit lines, whether the commit is in your branch or on which other branch it is (`git branch -r --contains <sha>` shows the same); do not edit an unrelated branch to silence the scan.
