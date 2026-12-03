## 6. Conflicts

These scenarios cover a PR that conflicts with main.

**CF-1**
- Given: the gate says `CONFLICTING`.
- Then: one conflict nudge ("merge origin/main"), taken from the CI budget, then a re-gate and a merge.
- Source: `loop.sh:105,237-266`. Test: `loop.sh#26`. Mark: PARITY.

**CF-2**
- Given: the PR still conflicts after that nudge.
- Then: `paused`, even if the CI budget has a nudge left.
- Source: `loop.sh:237-266`. Test: `loop.sh#27`. Mark: PARITY.

**CF-3**
- Given: finish.sh finds the PR conflicting (main moved after the gate).
- Then: it is treated as `RED mergeable=CONFLICTING`, with the conflict nudge, and then merged.
- Source: `loop.sh:347-350`. Test: `loop.sh#28`, `finish.sh#4`. Mark: PARITY.

**CF-4**
- The worker merges `origin/main` into its branch; it never rebases or force-pushes. A rewritten opencode branch
  is refused ("it is never forced").
- Source: `prompts/`, `oc-pr.sh`. Test: `oc-pr.sh#3`. Mark: PARITY.
