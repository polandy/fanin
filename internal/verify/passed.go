package verify

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// PassedMax bounds the passes a Passed keeps; the oldest go first.
const PassedMax = 1024

// gitRevParse is the git command that resolves a commit.
const gitRevParse = "rev-parse"

// The fingerprint commands print one sha256sum line over the stat data of a set of files in the worktree. A stage
// of the pipe that fails prints a line of its own to the same output, so a partial list never reads as a print.
const (
	// trackedPrint covers the tracked files with size, inode, mtime and ctime: a file written during a step has a
	// new ctime even when its content was put back.
	trackedPrint = "{ { git ls-files -z || echo failed >&3; } | " +
		"{ xargs -0 -r stat --printf='%n\\0%s %i %y %z\\n' || echo failed >&3; } | sha256sum; } 3>&1"
	// ignoredPrint covers the ignored files, which git status does not list, with size, mtime and ctime.
	ignoredPrint = "{ { git ls-files -z -o -i --exclude-standard || echo failed >&3; } | " +
		"{ xargs -0 -r stat --printf='%n\\0%s %y %z\\n' || echo failed >&3; } | sha256sum; } 3>&1"
	// printFields and printHex are the shape of a sha256sum line: the digest and the input's name.
	printFields = 2
	printHex    = 64
)

// passKey names what a stored pass holds for: one step command on one clean commit of one worktree, against one
// commit of the fetched base branch, with one state of the ignored files.
type passKey struct {
	project, host, tree, head, base, ignored, step, run string
}

// sameStep reports whether o is a pass of k's step on k's commit, whatever the ignored files were.
func (k passKey) sameStep(o passKey) bool {
	o.ignored = k.ignored
	return o == k
}

// sameTree reports whether o is a pass of k's worktree.
func (k passKey) sameTree(o passKey) bool {
	return k.project == o.project && k.host == o.host && k.tree == o.tree
}

// Passed remembers, in memory, the verify steps that passed on a clean commit, so a later call on that commit
// (the push guard after fanin_verify, a call after busy) does not run them again (SCENARIOS AW-68). It keeps
// passes only, of one head and base per worktree and one state of the ignored files per step.
type Passed struct {
	mu   sync.Mutex
	keys []passKey // oldest first
}

// NewPassed returns an empty store.
func NewPassed() *Passed { return &Passed{} }

// add stores k as the newest pass and drops the passes of its worktree on another head or base and the pass of
// its step on other ignored files.
func (p *Passed) add(k passKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = slices.DeleteFunc(p.keys, func(o passKey) bool {
		return k.sameStep(o) || o.sameTree(k) && (o.head != k.head || o.base != k.base)
	})
	p.keys = append(p.keys, k)
	if over := len(p.keys) - PassedMax; over > 0 {
		p.keys = slices.Delete(p.keys, 0, over)
	}
}

// has reports whether k is stored.
func (p *Passed) has(k passKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.keys, k)
}

// drop forgets the pass of k's step on k's commit.
func (p *Passed) drop(k passKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = slices.DeleteFunc(p.keys, k.sameStep)
}

// size is the number of stored passes.
func (p *Passed) size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.keys)
}

// treeState is what a verify call read of its worktree: the head commit, whether the tree has no uncommitted or
// untracked change, the commit of the fetched base branch and the fingerprints of the tracked and of the ignored
// files (each empty when unreadable or not asked for).
type treeState struct {
	head, base, files, ignored string
	clean                      bool
}

// reusable reports whether a pass may be stored for or read from this state: nothing of it is unreadable.
func (t treeState) reusable() bool {
	return t.clean && t.head != "" && t.base != "" && t.files != "" && t.ignored != ""
}

// sameTracked reports whether o is t but for the ignored files: no commit, base or tracked file was touched.
func (t treeState) sameTracked(o treeState) bool {
	o.ignored = t.ignored
	return o == t
}

// tier is one verify call's steps: where they run and the worktree state read last.
type tier struct {
	r     runtime.Runner
	p     config.Project
	tree  string
	env   []string
	owner string
	st    treeState
	end   *tierEnd // closed when the run ended; nil when nothing watches
	log   *slog.Logger
	// held closes when the drain holds verify runs: no further step starts (SCENARIOS RP-53).
	held <-chan struct{}
	// cut closes when the hold reached its limit: the running step is asked to end (SCENARIOS RP-59).
	cut <-chan struct{}
}

// key is step's pass on the state the tier read last.
func (c *tier) key(step config.VerifyStep) passKey {
	return passKey{project: c.p.Name, host: c.p.Host, tree: c.tree, head: c.st.head, base: c.st.base,
		ignored: c.st.ignored, step: step.Name, run: step.Run}
}

// state reads tree's head and cleanliness when Book or Passed needs them, and for Passed the base commit and the
// file fingerprints too. An unreadable head or state is an error; an unreadable base or fingerprint only rules
// out reuse.
func (s *Service) state(ctx context.Context, r runtime.Runner, p config.Project, tree string) (treeState, error) {
	if s.d.Book == nil && s.d.Passed == nil {
		return treeState{}, nil
	}
	git := func(argv ...string) (string, error) {
		res, err := r.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram}, argv...), Dir: tree,
			Timeout: headReadTimeout})
		return strings.TrimSpace(string(res.Stdout)), err
	}
	head, err := git(gitRevParse, "HEAD")
	if err != nil {
		return treeState{}, fmt.Errorf("verify: read the head of %s: %w", tree, err)
	}
	dirty, err := git("status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return treeState{}, fmt.Errorf("verify: read the state of %s: %w", tree, err)
	}
	st := treeState{head: head, clean: dirty == ""}
	if s.d.Passed == nil {
		return st, nil
	}
	if base, err := git(gitRevParse, "--verify", "--end-of-options",
		"refs/remotes/"+remote+"/"+p.Base+"^{commit}"); err == nil {
		st.base = base
	}
	if st.clean && st.base != "" {
		st.files, st.ignored = filePrint(ctx, r, tree, trackedPrint), filePrint(ctx, r, tree, ignoredPrint)
	}
	return st, nil
}

// filePrint runs a fingerprint command in tree; empty when it failed or printed anything but one digest line.
func filePrint(ctx context.Context, r runtime.Runner, tree, script string) string {
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, script}, Dir: tree,
		Timeout: headReadTimeout})
	if err != nil {
		return ""
	}
	f := strings.Fields(string(res.Stdout))
	if len(f) != printFields || len(f[0]) != printHex {
		return ""
	}
	return f[0]
}

// reread sets the tier's state from the worktree as it is now; an unreadable tree rules out reuse.
func (s *Service) reread(ctx context.Context, c *tier) {
	st, err := s.state(ctx, c.r, c.p, c.tree)
	if err != nil {
		s.d.Log.WarnContext(ctx, "verify: worktree state unreadable, no reuse", "project", c.p.Name,
			"err", err)
		st = treeState{}
	}
	c.st = st
}

// reused reports whether step already passed on the tier's state.
func (s *Service) reused(c *tier, step config.VerifyStep) bool {
	return s.d.Passed != nil && c.st.reusable() && s.d.Passed.has(c.key(step))
}

// reusedAtStart is, per step, whether it already passed on the state the call found. It is decided before any
// step runs, because a step that runs again may leave ignored output of its own behind.
func (s *Service) reusedAtStart(c *tier, steps []config.VerifyStep) []bool {
	skip := make([]bool, len(steps))
	for i, step := range steps {
		skip[i] = s.reused(c, step)
	}
	return skip
}

// settle stores step's pass, for the ignored files as they are now, when the tree was clean and has the same
// commit, base and untouched tracked files after the step as before it; any other outcome forgets the step's pass
// on that commit. The tier's state becomes the one read now.
func (s *Service) settle(ctx context.Context, c *tier, step config.VerifyStep, outcome faninmcp.Outcome) {
	if s.d.Passed == nil {
		return
	}
	before, key := c.st, c.key(step)
	s.reread(ctx, c)
	if !before.reusable() {
		return
	}
	if outcome == faninmcp.OutcomePass && c.st.reusable() && c.st.sameTracked(before) {
		s.d.Passed.add(c.key(step))
		return
	}
	s.d.Passed.drop(key)
}
