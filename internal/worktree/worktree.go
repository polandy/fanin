// Package worktree names and creates the git worktree and branch each worker run works in (SCENARIOS SP-12).
// internal/cleanup removes them after the merge.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

// The git program, the remote it works against and the porcelain keys of `git worktree list`.
const (
	gitProgram  = "git"
	remote      = "origin"
	headsRef    = "refs/heads/"
	remoteRef   = "refs/remotes/origin/"
	keyWorktree = "worktree "
	keyBranch   = "branch "
	// showRefMissing is the exit code of `git show-ref --verify --quiet` for a ref that does not exist.
	showRefMissing = 1
	// notAncestor is the exit code of `git merge-base --is-ancestor` when the first commit is not an ancestor.
	notAncestor = 1
	// lsRemoteMissing is the exit code of `git ls-remote --exit-code` for a ref that does not exist.
	lsRemoteMissing = 2
	// testFailed is the exit code of `test` for a false expression.
	testFailed = 1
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

var (
	// ErrInUse is a worktree path that has another branch checked out, or a branch checked out at another path.
	ErrInUse = errors.New("worktree: in use")
	// ErrBranchExists is a run's branch that exists locally without a worktree.
	ErrBranchExists = errors.New("worktree: branch exists")
	// ErrBranchMissing is a branch to continue that origin does not have.
	ErrBranchMissing = errors.New("worktree: branch missing on origin")
	// ErrDirty is a worktree with uncommitted or untracked files.
	ErrDirty = errors.New("worktree: dirty")
	// ErrUnpushed is a worktree whose HEAD origin's branch does not have.
	ErrUnpushed = errors.New("worktree: unpushed commits")
	// ErrLeftover is a directory of a finished worktree that could not be deleted.
	ErrLeftover = errors.New("worktree: leftover directory")
	// ErrGit is a git command that failed or could not run.
	ErrGit = errors.New("worktree: git failed")
	// ErrBaseMissing is a base ref a remote host's clone lacks; fanind feeds it from the mirror (RH-7).
	ErrBaseMissing = errors.New("worktree: base ref missing on host")
)

// HeldError is ErrInUse for a branch checked out in the worktree Holder; Release can free it.
type HeldError struct {
	Branch, Holder string
	msg            string
}

// Error names the branch, its holder and the fix.
func (e *HeldError) Error() string { return e.msg }

// Unwrap matches ErrInUse.
func (e *HeldError) Unwrap() error { return ErrInUse }

var (
	typeRe    = regexp.MustCompile(`^\s*([a-z]+)(\([^)]*\))?!?:\s*`)
	nonWordRe = regexp.MustCompile(`[^a-z0-9]+`)
)

// Tree is a run's worktree and the branch checked out there.
type Tree struct {
	Path   string
	Branch string
	// Adopt checks out origin/<Branch> as the run's branch instead of creating it from the base (SCENARIOS SP-17).
	Adopt bool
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

// HostRunners returns the runner that runs commands on the named remote host; an unknown host is an error.
type HostRunners func(host string) (runtime.Runner, error)

// Maker creates worktrees through a runner, one checkout at a time. A project on a remote host runs through the
// host's runner (RH-7 to RH-10).
type Maker struct {
	r     runtime.Runner
	hosts HostRunners
	mu    sync.Mutex
	locks map[string]*sync.Mutex
	// removeAll deletes a leftover directory; tests replace it.
	removeAll func(string) error
}

// New returns a Maker that runs git through r.
func New(r runtime.Runner) *Maker {
	return NewHosted(r, nil)
}

// NewHosted returns a Maker that runs git for local projects through local and for projects on another host through
// the runner hosts returns for that host. A nil hosts refuses every remote project.
func NewHosted(local runtime.Runner, hosts HostRunners) *Maker {
	return &Maker{r: local, hosts: hosts, locks: map[string]*sync.Mutex{}, removeAll: os.RemoveAll}
}

// isRemote reports whether p's checkout is on a host other than the control host.
func isRemote(p config.Project) bool { return p.Host != "" && p.Host != config.HostLocal }

// runner is the runner of p's host.
func (m *Maker) runner(p config.Project) (runtime.Runner, error) {
	if !isRemote(p) {
		return m.r, nil
	}
	if m.hosts == nil {
		return nil, fmt.Errorf("%w: project %s: no runner for host %s; set the host's keys in hosts.yaml", ErrGit, p.Name, p.Host)
	}
	r, err := m.hosts(p.Host)
	if err != nil {
		return nil, fmt.Errorf("%w: project %s: host %s: %w", ErrGit, p.Name, p.Host, err)
	}
	return r, nil
}

// Prepare makes t ready in p's checkout: a worktree that already has t.Branch at t.Path is reused (a follow-up
// run) after its dependency links that lead outside it are removed (SP-33); else origin/<base> is fetched and `git worktree add -b` creates both. A path or branch taken by another
// worktree is ErrInUse, a local branch without a worktree ErrBranchExists, any git failure ErrGit. With t.Adopt the
// new worktree checks out origin/<t.Branch> instead; a branch origin lacks is ErrBranchMissing (SP-17).
func (m *Maker) Prepare(ctx context.Context, p config.Project, t Tree) error {
	lock := m.lock(p)
	lock.Lock()
	defer lock.Unlock()
	res, err := m.git(ctx, p, "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}
	at, of := lookup(string(res.Stdout), t)
	switch {
	case at == t.Branch:
		if isRemote(p) {
			return nil
		}
		if _, err := RepairLinks(t.Path); err != nil {
			return err
		}
		return nil
	case at != "":
		return fmt.Errorf("%w: project %s: %s has branch %s checked out, not %s; remove that worktree with "+
			"`git worktree remove %s`", ErrInUse, p.Name, t.Path, at, t.Branch, t.Path)
	case of != "":
		return &HeldError{Branch: t.Branch, Holder: of, msg: fmt.Sprintf("%v: project %s: branch %s is checked out "+
			"in %s, not %s; remove that worktree with `git worktree remove %s`", ErrInUse, p.Name, t.Branch, of, t.Path,
			of)}
	}
	_, err = m.git(ctx, p, "show-ref", "--verify", "--quiet", headsRef+t.Branch)
	var exit *runtime.ExitError
	switch {
	case err == nil && t.Adopt:
		return m.adoptLocal(ctx, p, t)
	case err == nil:
		return fmt.Errorf("%w: project %s: branch %s exists without a worktree; check it out at %s with "+
			"`git worktree add %s %s` or delete it with `git branch -D %s`", ErrBranchExists, p.Name, t.Branch, t.Path,
			t.Path, t.Branch, t.Branch)
	case !errors.As(err, &exit) || exit.Code != showRefMissing:
		return err
	}
	from := p.Base
	if t.Adopt {
		from = t.Branch
		if err := m.onRemote(ctx, p, t.Branch); err != nil {
			return err
		}
	}
	if isRemote(p) {
		if err := m.fed(ctx, p, from); err != nil {
			return err
		}
	} else if _, err := m.git(ctx, p, "fetch", "--quiet", remote, from); err != nil {
		return err
	}
	_, err = m.git(ctx, p, "worktree", "add", "-b", t.Branch, t.Path, remote+"/"+from)
	return err
}

// adoptLocal checks out the local branch t.Branch at t.Path when it equals origin's; a diverging one is ErrBranchExists.
func (m *Maker) adoptLocal(ctx context.Context, p config.Project, t Tree) error {
	if err := m.onRemote(ctx, p, t.Branch); err != nil {
		return err
	}
	if !isRemote(p) {
		if _, err := m.git(ctx, p, "fetch", "--quiet", remote, t.Branch); err != nil {
			return err
		}
	}
	local, err := m.git(ctx, p, "rev-parse", "--verify", headsRef+t.Branch)
	if err != nil {
		return err
	}
	origin, err := m.git(ctx, p, "rev-parse", "--verify", remoteRef+t.Branch)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(local.Stdout)) != strings.TrimSpace(string(origin.Stdout)) {
		return fmt.Errorf("%w: project %s: local branch %s differs from %s/%s; push or discard its commits, or delete "+
			"it with `git branch -D %s`", ErrBranchExists, p.Name, t.Branch, remote, t.Branch, t.Branch)
	}
	_, err = m.git(ctx, p, "worktree", "add", t.Path, t.Branch)
	return err
}

// Release removes the worktree at path and its local branch so another worktree can check the branch out. A worktree
// with uncommitted files is ErrDirty, one whose HEAD origin's branch lacks ErrUnpushed, any git failure ErrGit; each
// leaves worktree and branch as they were (SP-19).
func (m *Maker) Release(ctx context.Context, p config.Project, path, branch string) error {
	lock := m.lock(p)
	lock.Lock()
	defer lock.Unlock()
	if err := m.Adoptable(ctx, p, path); err != nil {
		return err
	}
	if !isRemote(p) {
		if _, err := m.git(ctx, p, "fetch", "--quiet", remote, branch); err != nil {
			return err
		}
	}
	_, err := m.gitIn(ctx, p, path, "merge-base", "--is-ancestor", "HEAD", remoteRef+branch)
	var exit *runtime.ExitError
	switch {
	case errors.As(err, &exit) && exit.Code == notAncestor:
		return fmt.Errorf("%w: project %s: %s has commits that %s/%s lacks; push them from there", ErrUnpushed, p.Name,
			path, remote, branch)
	case err != nil:
		return err
	}
	if _, err := m.git(ctx, p, "worktree", "remove", path); err != nil {
		return err
	}
	_, err = m.git(ctx, p, "branch", "-D", branch)
	return err
}

// Adoptable is nil when the worktree at path has no uncommitted or untracked files, so a run may work there; else
// ErrDirty (SP-35).
func (m *Maker) Adoptable(ctx context.Context, p config.Project, path string) error {
	res, err := m.gitIn(ctx, p, path, "status", "--porcelain")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(res.Stdout)) != "" {
		return fmt.Errorf("%w: project %s: %s has uncommitted files; commit or discard them, or remove it with "+
			"`git worktree remove --force %s`", ErrDirty, p.Name, path, path)
	}
	return nil
}

// fed is nil when a remote host's clone has refs/remotes/origin/<ref>, which fanind feeds from the mirror; else
// ErrBaseMissing (RH-7).
func (m *Maker) fed(ctx context.Context, p config.Project, ref string) error {
	_, err := m.git(ctx, p, "show-ref", "--verify", "--quiet", remoteRef+ref)
	var exit *runtime.ExitError
	if errors.As(err, &exit) && exit.Code == showRefMissing {
		return fmt.Errorf("%w: project %s: host %s has no %s%s in %s; fanind feeds it from the mirror before a spawn: "+
			"check the mirror of project %s and the host's ssh access", ErrBaseMissing, p.Name, p.Host, remoteRef, ref, p.Path,
			p.Name)
	}
	return err
}

// onRemote is nil when origin has branch, ErrBranchMissing when it has not. A remote host has no fetchable origin:
// it asks for the ref fanind fed.
func (m *Maker) onRemote(ctx context.Context, p config.Project, branch string) error {
	var err error
	if isRemote(p) {
		_, err = m.git(ctx, p, "show-ref", "--verify", "--quiet", remoteRef+branch)
	} else {
		_, err = m.git(ctx, p, "ls-remote", "--exit-code", remote, "refs/heads/"+branch)
	}
	var exit *runtime.ExitError
	missing := lsRemoteMissing
	if isRemote(p) {
		missing = showRefMissing
	}
	if errors.As(err, &exit) && exit.Code == missing {
		return fmt.Errorf("%w: project %s: %s has no branch %s; push it or name another branch", ErrBranchMissing,
			p.Name, remote, branch)
	}
	return err
}

// lock is the mutex of p's checkout; a remote one is keyed <host>:<path> (RH-7).
func (m *Maker) lock(p config.Project) *sync.Mutex {
	key := p.Path
	if isRemote(p) {
		key = p.Host + ":" + p.Path
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.locks[key]
	if !ok {
		l = &sync.Mutex{}
		m.locks[key] = l
	}
	return l
}

// git runs git in p's checkout; a failure wraps ErrGit and names the command.
func (m *Maker) git(ctx context.Context, p config.Project, args ...string) (runtime.Result, error) {
	return m.gitIn(ctx, p, p.Path, args...)
}

// gitIn runs git in dir, a worktree of p.
func (m *Maker) gitIn(ctx context.Context, p config.Project, dir string, args ...string) (runtime.Result, error) {
	r, err := m.runner(p)
	if err != nil {
		return runtime.Result{}, err
	}
	argv := append([]string{gitProgram, "-C", dir}, args...)
	res, err := r.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.GitLimit(args...)})
	if err != nil {
		return res, fmt.Errorf("%w: project %s: git %s: %w", ErrGit, p.Name, strings.Join(args, " "), err)
	}
	return res, nil
}

// lookup reads a porcelain listing: at is the branch checked out at t.Path, of the path that has t.Branch.
func lookup(porcelain string, t Tree) (at, of string) {
	var tree string
	for _, line := range strings.Split(porcelain, "\n") {
		switch {
		case strings.HasPrefix(line, keyWorktree):
			tree = strings.TrimPrefix(line, keyWorktree)
		case strings.HasPrefix(line, keyBranch+headsRef):
			b := strings.TrimPrefix(line, keyBranch+headsRef)
			if filepath.Clean(tree) == filepath.Clean(t.Path) {
				at = b
			}
			if b == t.Branch {
				of = tree
			}
		}
	}
	return at, of
}
