package runtime

// The variables that name a process's temp directory.
const (
	EnvTempDir = "TMPDIR"
	// EnvClaudeTempDir is Claude Code's own temp directory; its scratchpad lands in <dir>/claude-<uid>/.
	EnvClaudeTempDir = "CLAUDE_CODE_TMPDIR"
)

// TempEnv points a process at the temp directory dir; an empty dir adds nothing.
func TempEnv(dir string) []string {
	if dir == "" {
		return nil
	}
	return []string{EnvTempDir + "=" + dir}
}

// ClaudeTempEnv is TempEnv for a claude process, whose scratchpad then lands in dir too.
func ClaudeTempEnv(dir string) []string {
	if dir == "" {
		return nil
	}
	return append(TempEnv(dir), EnvClaudeTempDir+"="+dir)
}
