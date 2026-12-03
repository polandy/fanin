package guard

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// The git program and the subcommands the guard looks at.
const (
	gitBin    = "git"
	subPush   = "push"
	subCommit = "commit"
)

// separators split a shell command line into simple commands.
var separators = regexp.MustCompile(`&&|\|\||[;|&\n(){}]`)

// gitOptionsWithArg are git's global options whose value is the next word.
var gitOptionsWithArg = []string{"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--exec-path"}

// gitCall is one git invocation found in a command line.
type gitCall struct {
	sub  string
	args []string
}

// has reports whether the call has one of flags as an argument.
func (c gitCall) has(flags ...string) bool {
	return slices.ContainsFunc(c.args, func(a string) bool { return slices.Contains(flags, a) })
}

// gitCalls lists the git invocations in a shell command line. It reads words, not shell syntax: a hook is a guard
// rail for an honest worker, the sandbox is the wall.
func gitCalls(command string) []gitCall {
	var out []gitCall
	for _, seg := range separators.Split(command, -1) {
		words := strings.Fields(seg)
		for len(words) > 0 && strings.Contains(words[0], "=") && !strings.HasPrefix(words[0], "-") {
			words = words[1:]
		}
		if len(words) == 0 || path.Base(unquote(words[0])) != gitBin {
			continue
		}
		words = words[1:]
		for len(words) > 0 && strings.HasPrefix(words[0], "-") {
			skip := 1
			if slices.Contains(gitOptionsWithArg, words[0]) {
				skip = 2
			}
			words = words[min(skip, len(words)):]
		}
		if len(words) == 0 {
			continue
		}
		call := gitCall{sub: unquote(words[0])}
		for _, w := range words[1:] {
			call.args = append(call.args, unquote(w))
		}
		out = append(out, call)
	}
	return out
}

func unquote(s string) string { return strings.Trim(s, `"'`) }
