Your PR breaks a rule of this project that fanind checks before CI: {{HINT}}

Fix it in your worktree (change the PR title with `gh pr edit` or the forge's equivalent; add a missing trailer to a commit message with a new commit or an amend of your own branch, pushed with `git push --force-with-lease origin <branch>`), run the tests, push, then call the MCP tool `fanin_report` once with `done_pr` and this PR's number (or run `fanin report` if you have no MCP) and end with your status line. This is no fix round: fanin gates the PR once the rule is met.
