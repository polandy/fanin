// Package allowrule parses and matches the entries of a project's permission allowlist
// (docs/dev/spec/permission.md, SCENARIOS PM-1, PM-3, PM-5).
package allowrule

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ErrRule is an allowlist entry that is no valid rule.
var ErrRule = errors.New("allowrule: invalid rule")

// prefixStar is the legacy "everything that starts with this word" suffix of a Bash rule.
const prefixStar = ":*"

// toolPattern is the tool name of a rule: a Claude Code tool or an MCP tool.
var toolPattern = regexp.MustCompile(`^(mcp__[A-Za-z0-9_-]+|[A-Z][A-Za-z0-9_]*)$`)

// bashTool is Claude Code's shell tool.
const bashTool = "Bash"

// blanketTools are the tools whose rule must name a command or path; an entry for all of them approves anything.
var blanketTools = []string{bashTool, "Edit", "Write", "MultiEdit", "NotebookEdit"}

// blanketSpecs are the specifiers that match every command or path.
var blanketSpecs = []string{"*", "**", prefixStar, "/**", "**/*", "/*"}

// bashUnsafe are the characters a Bash command may not hold to be approved by a pattern: with them one allowed
// prefix could carry another command.
const bashUnsafe = ";&|<>$`\n\r(){}"

// Rule is one allowlist entry: a tool, alone or with a command or path pattern.
type Rule struct {
	Tool string
	// Spec is the pattern in parentheses; * matches any run of characters.
	Spec string
	// Specific is true when the rule has a Spec.
	Specific bool
}

// Parse reads an entry such as Read or Bash(git status*). A malformed entry, and a blanket one for a tool that runs
// commands or writes files, is ErrRule.
func Parse(s string) (Rule, error) {
	tool, spec, specific := s, "", false
	if i := strings.IndexByte(s, '('); i >= 0 {
		if !strings.HasSuffix(s, ")") {
			return Rule{}, fmt.Errorf("%w: %q has no closing parenthesis; write Tool or Tool(pattern)", ErrRule, s)
		}
		tool, spec, specific = s[:i], s[i+1:len(s)-1], true
		if strings.TrimSpace(spec) == "" {
			return Rule{}, fmt.Errorf("%w: %q has an empty pattern; name a command or path or drop the parentheses",
				ErrRule, s)
		}
	}
	if !toolPattern.MatchString(tool) {
		return Rule{}, fmt.Errorf("%w: %q does not start with a tool name such as Read or Bash; write Tool or Tool(pattern)",
			ErrRule, s)
	}
	if slices.Contains(blanketTools, tool) && (!specific || slices.Contains(blanketSpecs, spec)) {
		return Rule{}, fmt.Errorf("%w: %q approves every %s call; name the commands or paths, such as %s(make lint*)",
			ErrRule, s, tool, tool)
	}
	return Rule{Tool: tool, Spec: spec, Specific: specific}, nil
}

// Match reports whether the call of tool with input (its command or path) is approved by the rule. A Bash command
// or path with a .. segment, and a Bash command with shell operators, is never approved by a pattern.
func (r Rule) Match(tool, input string) bool {
	if tool != r.Tool {
		return false
	}
	if !r.Specific {
		return true
	}
	if input == "" {
		return false
	}
	if tool == bashTool {
		if strings.ContainsAny(input, bashUnsafe) || hasDotDot(input) {
			return false
		}
	} else if hasDotDot(input) {
		return false
	}
	if prefix, ok := strings.CutSuffix(r.Spec, prefixStar); ok {
		return input == prefix || strings.HasPrefix(input, prefix+" ")
	}
	return glob(r.Spec, input)
}

// hasDotDot reports a .. segment in any space-separated word of input.
func hasDotDot(input string) bool {
	for _, word := range strings.Fields(input) {
		if slices.Contains(strings.Split(word, "/"), "..") {
			return true
		}
	}
	return false
}

// glob matches s against pattern, where * matches any run of characters.
func glob(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	rest, ok := strings.CutPrefix(s, parts[0])
	if !ok {
		return false
	}
	last := parts[len(parts)-1]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, p)
		if i < 0 {
			return false
		}
		rest = rest[i+len(p):]
	}
	return strings.HasSuffix(rest, last)
}
