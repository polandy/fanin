Hard limits. Breaking one can take down live hosts or leak secrets:
- Never run `nixos-rebuild`, `switch`, a deploy, or anything with `sudo`.
- Never open, decrypt, print or grep anything under `secrets/`, `~/.ssh` or any key or token file.
- Never `ssh`/`scp` to any other host and never run `herdr`.
- Never touch the main checkout or other worktrees. Hooks deny a push to `{{BASE}}`, a plain `--force`, a force push to any branch but your own, and a commit on `{{BASE}}`; update your branch with `git merge origin/{{BASE}}`. You may rebase your own branch and push it with exactly `git push --force-with-lease origin {{BRANCH}}`; a lease push without that refspec is denied. These limits cover the project repo (`origin`) only: a step the project's own docs require in another repo (e.g. an assets repo for PR screenshots) is part of the task, not an owner decision.
