# Vendored skill originals

Unchanged copies of external agent skills, one directory per source and full commit:
`third_party/skills/<source>/<full-40-hex-sha>/`, with the upstream licence file inside. This tree is outside every
skill search path (`.claude/skills`, `internal/skills`): nothing here is loaded or shipped. The text fanin ships is
its own rewrite, see [skill intake](../../docs/dev/skill-intake.md).
