package forge

import (
	"net/url"
	"strconv"
	"strings"
)

// Links builds the web URLs of one repository on its forge (SCENARIOS UI-29). The zero value links nothing.
type Links struct {
	root string
	kind Kind
}

// NewLinks returns the links of repo on a forge of kind at base; GitHub without a base is github.com, any other
// forge without a base, an unknown kind or a missing repo links nothing.
func NewLinks(kind Kind, base, repo string) Links {
	base = strings.TrimRight(base, "/")
	if repo == "" {
		return Links{}
	}
	switch kind {
	case KindGitHub:
		if base == "" {
			base = GitHubURL
		}
	case KindGitea:
		if base == "" {
			return Links{}
		}
	default:
		return Links{}
	}
	return Links{root: base + "/" + repo, kind: kind}
}

// Valid reports whether l links anything.
func (l Links) Valid() bool { return l.root != "" }

// PRBase is the URL a PR number is appended to.
func (l Links) PRBase() string {
	switch {
	case !l.Valid():
		return ""
	case l.kind == KindGitea:
		return l.root + "/pulls/"
	}
	return l.root + "/pull/"
}

// CommitBase is the URL a commit SHA is appended to.
func (l Links) CommitBase() string { return l.under("/commit/") }

// BranchBase is the URL a branch name is appended to, each path segment escaped.
func (l Links) BranchBase() string {
	if l.kind == KindGitea {
		return l.under("/src/branch/")
	}
	return l.under("/tree/")
}

// RunBase is the URL a CI run id is appended to.
func (l Links) RunBase() string { return l.under("/actions/runs/") }

func (l Links) under(path string) string {
	if !l.Valid() {
		return ""
	}
	return l.root + path
}

// PR is the page of PR n; empty for n < 1.
func (l Links) PR(n int) string {
	if n < 1 || !l.Valid() {
		return ""
	}
	return l.PRBase() + strconv.Itoa(n)
}

// Commit is the page of commit sha.
func (l Links) Commit(sha string) string {
	if sha == "" || !l.Valid() {
		return ""
	}
	return l.CommitBase() + url.PathEscape(sha)
}

// Branch is the tree page of branch.
func (l Links) Branch(branch string) string {
	if branch == "" || !l.Valid() {
		return ""
	}
	parts := strings.Split(branch, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return l.BranchBase() + strings.Join(parts, "/")
}

// Run is the page of CI run id.
func (l Links) Run(id int64) string {
	if id < 1 || !l.Valid() {
		return ""
	}
	return l.RunBase() + strconv.FormatInt(id, 10)
}
