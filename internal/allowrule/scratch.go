package allowrule

import "regexp"

// scratchArg is one path argument: no space, quote, glob or shell character.
const scratchArg = `[A-Za-z0-9._/+-]+`

// scratchDir is a directory in a worker's scratchpad, /tmp/claude-<uid>/<project>/<session>/scratchpad[/...].
const scratchDir = `/tmp/claude-[0-9]+/` + scratchArg + `/scratchpad(?:/` + scratchArg + `)?`

// scratchCalls are the only scratch commands fanind approves for every worker: one temp directory or one
// extraction, with exactly the arguments named (SCENARIOS PM-7). Nothing that deletes.
var scratchCalls = []*regexp.Regexp{
	regexp.MustCompile(`^mktemp -d -p ` + scratchDir + `$`),
	regexp.MustCompile(`^unzip (?:-q )?-d ` + scratchDir + ` ` + scratchArg + `\.zip$`),
}

// Scratch reports whether a Bash command is one of the fixed scratch forms. A .. path segment never is.
func Scratch(tool, input string) bool {
	if tool != bashTool || hasDotDot(input) {
		return false
	}
	for _, re := range scratchCalls {
		if re.MatchString(input) {
			return true
		}
	}
	return false
}
