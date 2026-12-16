# fanin user documentation

fanin runs coding agents on your projects' task lists and merges their pull requests once CI and its review are
green. `fanind` is the daemon, `fanin` the CLI; see the [README](../../README.md) for what it is and a quick start.

- [Install](install.md): prerequisites, build, directories, secrets, the systemd unit, branch protection, upgrade
- [Configuration](configuration.md): the config directory and every key, `fanin config validate`, `fanin config
  effective` and reloading at runtime
- [Operation](operation.md): starting and stopping `fanind`, the owner commands, task states, holds, questions,
  the web UI, the owner and worker MCP servers, metrics and `fanin doctor`
- [API, tokens and MCP](api.md): the credentials and which route takes which, the served OpenAPI spec, a Go example
  with `fanin confirm`, and the MCP setup
- [Pre-go check](pre-go-check.md): `pre_go_check`, the command whose output goes with a ready PR
