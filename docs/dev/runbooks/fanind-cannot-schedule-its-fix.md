# Runbook: fanind cannot schedule its own fix

Use when the red that blocks fanind sits in fanind itself (the lane, a hold, the gate), so a fix task of fanind
cannot start: a `fix_blocked` question (`stop_hold`, `no_slot`, `depth`, `store_unreadable`), a deadlock alarm, or a
ci hold whose fix task never runs. Rules: [ADR-0021](../adr/0021-fix-admission.md).

1. **Pause the project** so fanind starts nothing more: `fanin pause <project>`. Running
   workers finish or park; do not cancel a running task you may need.
2. **Fix in an owner session**, in its own worktree and branch from `origin/main` (`git worktree add
   ../fanin-<slug> -b fix/<slug> origin/main`). Never in the main checkout. Test first, `make ci` green.
3. **Normal PR** from that branch, with forge CI. No bypass of a check, no rerun of a red job to get green.
4. **Merge on the owner's go** for that very PR (squash, hand-written Conventional Commit, `--match-head-commit`).
5. **Deploy** fanind from the merged main with the usual deploy (`scripts/deploy-self.sh`); then resume the project
   (`fanin resume <project>`) and lift the hold that the fix cleared (`fanin hold lift <id>`).
6. Check `fanin overview`: the `fix_blocked` question is answered and no lane task is left waiting.
