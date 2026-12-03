## 13. deploy-release

**DR-1**
- Given: a GitHub repo with a release tag.
- Then:
  - Find the tag (`v`, plain or `<repo>-v`; 10 lookups at 30 s).
  - Find the docker-push workflow run and watch it.
  - Read the image digest.
  - Find exactly one compose module in the NixOS config repo's `origin/master`.
  - If already current: "nothing to do". Else run `loop.sh <nixos-project> --task "bump …" --model sonnet`
    (`--print-task` only prints).
- Source: `deploy-release.sh`. Test: `internal/intake/release_test.go`. Mark: CHANGES.
  Becomes an intake source (release webhook, IN-5) that queues a task on the NixOS config repo. The nixos code gate
  (owner's go) applies.

**DR-2**
- No or several compose modules, no workflow, or no digest: ERROR, no task.
- Source: `deploy-release.sh`. Test: `internal/intake/release_test.go`. Mark: PARITY.
