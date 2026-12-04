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

// Push flags and refspec syntax the force check reads.
const (
	flagForce      = "--force"
	flagLease      = "--force-with-lease"
	flagIfIncludes = "--force-if-includes"
	prefixHeads    = "refs/heads/"
	refHead        = "HEAD"
	flagAll        = "--all"
	flagMirror     = "--mirror"
	flagTags       = "--tags"
	flagPrune      = "--prune"
)

// forceKind says how a push call forces: plainForce is a rewrite without a lease, leaseForce one with it.
type forceKind int

const (
	noForce forceKind = iota
	leaseForce
	plainForce
)

// pushForce classifies a push call: --force, -f (alone or inside a short-flag group) and a +refspec are plain
// force; --force-with-lease and --force-if-includes are a lease.
func (c gitCall) pushForce() forceKind {
	kind := noForce
	for _, a := range c.args {
		switch {
		case a == flagForce, strings.HasPrefix(a, flagForce+"="):
			return plainForce
		case a == flagLease, strings.HasPrefix(a, flagLease+"="), a == flagIfIncludes:
			kind = leaseForce
		case strings.HasPrefix(a, "--"):
		case strings.HasPrefix(a, "-") && strings.Contains(a, "f"):
			return plainForce
		case strings.HasPrefix(a, "+"):
			return plainForce
		}
	}
	return kind
}

// pushTargets are the destination branches of a push call: the refspecs after the remote, HEAD standing for own.
// A push without a refspec has none.
func (c gitCall) pushTargets(own string) []string {
	var words []string
	for _, a := range c.args {
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	if len(words) < 2 {
		return nil
	}
	var out []string
	for _, spec := range words[1:] {
		dst := spec
		if _, after, ok := strings.Cut(spec, ":"); ok {
			dst = after
		}
		dst = strings.TrimPrefix(dst, prefixHeads)
		if dst == refHead {
			dst = own
		}
		out = append(out, dst)
	}
	return out
}
