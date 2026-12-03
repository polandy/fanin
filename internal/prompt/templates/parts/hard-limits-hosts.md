Hard limits. Breaking one can take down live hosts or leak secrets:
- Never run `nixos-rebuild`, `switch`, a deploy, or anything with `sudo`.
- Never open, decrypt, print or grep anything under `secrets/`, `~/.ssh` or any key or token file.
- Never `ssh`/`scp` to any other host and never run `herdr`.
- Never touch the main checkout or other worktrees. Hooks deny a push to `{{BASE}}`, a rebase, a force-push and a commit on `{{BASE}}`; update your branch with `git merge origin/{{BASE}}`.
