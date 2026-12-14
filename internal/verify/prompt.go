package verify

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/headless"
)

func addUsage(a, b headless.Usage) headless.Usage {
	return headless.Usage{Input: a.Input + b.Input, Output: a.Output + b.Output,
		CacheCreation: a.CacheCreation + b.CacheCreation, CacheRead: a.CacheRead + b.CacheRead, Missing: a.Missing || b.Missing}
}

// prompt is the run's prompt: the skill, then fanin's rules for the run.
func (v *Verifier) prompt(req Request, pr forge.PR, wt string, res Result, refused []string) string {
	features := res.Features
	var b strings.Builder
	fmt.Fprintf(&b, "/%s\n\n", v.cfg.Skill)
	fmt.Fprintf(&b, "fanin rules for this run: verify only. The current directory is head %s of branch %s, checked out "+
		"detached. Drive these features: %s.\n", pr.HeadSHA, pr.HeadBranch, strings.Join(features, ", "))
	fmt.Fprintf(&b, "Your current directory is already the worktree: call the skill's helpers by relative path "+
		"without cd, as `bash %s/<helper>` or `%s/<helper>`. %s is set to the evidence directory already: use no "+
		"VAR=value prefix and no export, and write a redirect to an absolute path below it, never via $%s.\n",
		filepath.Join(skillsDir, v.cfg.Skill, helpersDir), filepath.Join(skillsDir, v.cfg.Skill, helpersDir),
		EvidenceEnv, EvidenceEnv)
	fmt.Fprintf(&b, "Permissions: only these calls are allowed: %s. Make one command per call, no pipe or chain into a "+
		"tool outside that list, and read files with Read instead of cat, head or tail. %s is set already: never echo it.\n",
		strings.Join(Tools(v.cfg.Skill, wt), ", "), EvidenceEnv)
	for _, call := range refused {
		fmt.Fprintf(&b, "Your earlier run was refused a call: do not call %s; it is refused.\n", call)
	}
	fmt.Fprintf(&b, "Save evidence below %s (one directory per feature). When done, write %s there, then %s last:\n",
		req.Evidence, VerdictFile, ManifestFile)
	fmt.Fprintf(&b, "- %s: {\"verdict\":\"pass|fail|skill_broken\",\"reasons\":[...],\"features\":[{\"name\":\"<feature>\","+
		"\"verdict\":\"pass|fail|skipped\",\"reasons\":[...]}]}; fail means the head is broken, skill_broken means the "+
		"skill failed, not the head. List each feature above once; pass needs no failed feature, fail at least one "+
		"(with reasons).\n", VerdictFile)
	fmt.Fprintf(&b, "- %s: {\"head\":\"%s\",\"files\":[{\"name\":\"<path below the directory>\","+
		"\"kind\":\"screenshot|terminal|side-effect\",\"feature\":\"<feature>\",\"bytes\":N,\"sha256\":\"<hex>\"}]}; "+
		"list only the evidence files you saved; never list %s, %s or %s.\n", ManifestFile, pr.HeadSHA, PidsFile, VerdictFile, ManifestFile)
	fmt.Fprintf(&b, "Append the PID of every process you start to %s, one per line; fanin stops those groups when you "+
		"end. Never delete evidence. No commits, no pushes, no sudo.\n", filepath.Join(req.Evidence, PidsFile))
	if len(res.formal) > 0 {
		b.WriteString(formalPrompt(res.formal))
	}
	return b.String()
}
