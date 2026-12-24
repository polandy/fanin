package worktree

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// The branch types a hint may lead with; any other text makes a TypeDefault branch.
const (
	TypeDefault  = "feat"
	TypeAnalysis = "docs"
	// AnalysisWord leads the slug of an analysis branch.
	AnalysisWord = "analysis"
)

// Types are the Conventional Commit types a branch may take from its hint.
var Types = forge.CommitTypes

// How much of the hint goes into a slug.
const (
	maxWords    = 4
	maxWordsLen = 40
)

// Tree is a run's worktree and the branch checked out there.
type Tree struct {
	Path   string
	Branch string
	// Adopt checks out origin/<Branch> as the run's branch instead of creating it from the base (SCENARIOS SP-17).
	Adopt bool
	// From, when set, is the commit of origin/<FromBranch> a new branch starts at in place of the base (SCENARIOS CH-81).
	From, FromBranch string
}

// For names the worktree of a task: <dir>/<repo>-<slug> on <type>/<slug>, where dir is the project's worktree_dir
// or the checkout's parent, type comes from the hint's Conventional Commit prefix and slug is the task number
// plus the hint's first words. The task ID makes it unique within the project.
func For(p config.Project, task string, analysis bool, text string) Tree {
	typ := TypeDefault
	if m := typeRe.FindStringSubmatch(text); m != nil && slices.Contains(Types, m[1]) {
		typ, text = m[1], text[len(m[0]):]
	}
	words := strings.Fields(nonWordRe.ReplaceAllString(strings.ToLower(text), " "))
	if analysis {
		typ, words = TypeAnalysis, append([]string{AnalysisWord}, words...)
	}
	slug := sanitize(strings.TrimPrefix(task, p.Name+"-"))
	if w := cut(words[:min(len(words), maxWords)]); w != "" {
		slug += "-" + w
	}
	dir := p.WorktreeDir
	if dir == "" {
		dir = filepath.Dir(p.Path)
	}
	return Tree{Path: filepath.Join(dir, filepath.Base(p.Path)+"-"+slug), Branch: typ + "/" + slug}
}

// Prefix is the directory name every worktree of task starts with: <repo>-<task number>.
func Prefix(p config.Project, task string) string {
	return filepath.Base(p.Path) + "-" + sanitize(strings.TrimPrefix(task, p.Name+"-"))
}

// Owns reports whether the worktree at dir belongs to the task whose Prefix is prefix.
func Owns(prefix, dir string) bool {
	name := filepath.Base(dir)
	return name == prefix || strings.HasPrefix(name, prefix+"-")
}

func sanitize(s string) string {
	return strings.Join(strings.Fields(nonWordRe.ReplaceAllString(strings.ToLower(s), " ")), "-")
}

// cut joins words with dashes, dropping trailing words beyond maxWordsLen; the first word always stays.
func cut(words []string) string {
	out := ""
	for i, w := range words {
		if i > 0 && len(out)+1+len(w) > maxWordsLen {
			break
		}
		if i > 0 {
			out += "-"
		}
		out += w
	}
	return out
}

var (
	typeRe    = regexp.MustCompile(`^\s*([a-z]+)(\([^)]*\))?!?:\s*`)
	nonWordRe = regexp.MustCompile(`[^a-z0-9]+`)
)
