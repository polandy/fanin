package verify

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/runtime/headless"
)

const (
	// approvalMarker is claude's text for a call no permission rule allows.
	approvalMarker = "requires approval"
	// DeniedCallCap is the most characters kept of each refused call (SCENARIOS VF-48).
	DeniedCallCap = 500
	// EvidenceEnv names the evidence directory in the run's environment: claude allows no call past a VAR=value
	// prefix or an export, so fanin sets it (SCENARIOS VF-47).
	EvidenceEnv = "EVIDENCE_DIR"
	bashTool    = "Bash"
)

// ErrPermissionDenied is a run that could not end because fanin's permission rules refused a call: a fanin config
// error, not the skill's and not the head's.
var ErrPermissionDenied = errors.New("verify: the run's permissions refused a call")

// AllowedTools are what every verify run may use: read the repo, save evidence, run the build and drive tools the
// skill names. Tools adds the skill's own helpers.
var AllowedTools = []string{
	"Read", "Grep", "Glob", "Skill", "Write",
	"Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)",
	"Bash(make:*)", "Bash(go:*)", "Bash(npm:*)", "Bash(npx:*)", "Bash(node:*)", "Bash(curl:*)",
	"Bash(sha256sum:*)", "Bash(mkdir:*)", "Bash(ls:*)", "Bash(cat:*)", "Bash(sleep:*)",
}

// DeniedTools are refused even where AllowedTools or the edit permission mode would allow them: no deletes, no git
// writes, no gh, no sudo, no kill.
var DeniedTools = []string{
	"Bash(rm:*)", "Bash(gh:*)", "Bash(sudo:*)", "Bash(kill:*)", "Bash(pkill:*)",
	"Bash(git push:*)", "Bash(git commit:*)", "Bash(git reset:*)", "Bash(git checkout:*)", "Bash(git merge:*)",
	"Bash(git rebase:*)",
}

// Tools are AllowedTools plus the helper scripts of skill in worktree wt at any depth, run through bash or directly,
// relative or absolute; claude checks each part of a compound command and needs no rule for a cd into wt.
func Tools(skill, wt string) []string {
	rel := filepath.Join(skillsDir, skill)
	abs := filepath.Join(wt, rel)
	return append(slices.Clone(AllowedTools), "Bash(bash "+rel+"/*)", "Bash("+rel+"/*)", "Bash(./"+rel+"/*)",
		"Bash(bash "+abs+"/*)", "Bash("+abs+"/*)")
}

// deniedCalls names the distinct calls a run was refused, each cut to DeniedCallCap, from claude's denials and any
// answer or reason that says approval was required; empty for none.
func deniedCalls(out headless.Result, reasons []string) string {
	var calls []string
	add := func(call string) {
		if r := []rune(call); len(r) > DeniedCallCap {
			call = string(r[:DeniedCallCap])
		}
		if !slices.Contains(calls, call) {
			calls = append(calls, call)
		}
	}
	for _, d := range out.Denials {
		add(cmp.Or(d.Command, d.Tool))
	}
	for _, text := range append([]string{out.Output}, reasons...) {
		if strings.Contains(text, approvalMarker) {
			add(text)
		}
	}
	return strings.Join(calls, "; ")
}

var segmentSplit = regexp.MustCompile(`&&|\|\||[;|\n]`)

// runMistakes are the refused calls that are the run's own mistake: every denial is a Bash call with a part no
// AllowedTools entry or skill helper rule allows. Any other denial (an allowed call, a non-Bash tool, a denial
// without a call) makes it fanin's config error, and the result is empty.
func runMistakes(out headless.Result, skill, wt string) []string {
	if len(out.Denials) == 0 {
		return nil
	}
	rules := Tools(skill, wt)
	var calls []string
	for _, d := range out.Denials {
		if d.Tool != bashTool || d.Command == "" || allowedCall(rules, d.Command) {
			return nil
		}
		call := d.Command
		if r := []rune(call); len(r) > DeniedCallCap {
			call = string(r[:DeniedCallCap])
		}
		if !slices.Contains(calls, call) {
			calls = append(calls, call)
		}
	}
	return calls
}

// allowedCall reports whether every part of a compound command matches a Bash rule.
func allowedCall(rules []string, command string) bool {
	for _, part := range segmentSplit.Split(command, -1) {
		part = strings.TrimSpace(part)
		if part == "" || strings.HasPrefix(part, "cd ") {
			continue
		}
		if !slices.ContainsFunc(rules, func(rule string) bool { return ruleMatches(rule, part) }) {
			return false
		}
	}
	return true
}

func ruleMatches(rule, part string) bool {
	body, ok := strings.CutPrefix(rule, bashTool+"(")
	if !ok {
		return false
	}
	body = strings.TrimSuffix(body, ")")
	if prefix, ok := strings.CutSuffix(body, ":*"); ok {
		return part == prefix || strings.HasPrefix(part, prefix+" ")
	}
	if prefix, ok := strings.CutSuffix(body, "*"); ok {
		return strings.HasPrefix(part, prefix)
	}
	return part == body
}

func permissionError(req Request, denied string, cause error) error {
	err := fmt.Errorf("%w: verify of %s#%d: refused %s; a fanin config error, not the skill's or the head's: allow the "+
		"call in fanin's verify.Tools or the verify prompt (internal/verify/permissions.go, agent.go), then lift the hold",
		ErrPermissionDenied, req.Repo, req.Number, denied)
	if cause != nil {
		return fmt.Errorf("%w (%w)", err, cause)
	}
	return err
}
