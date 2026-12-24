package verify

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// PassedMax bounds the passes a Passed keeps; the oldest go first.
const PassedMax = 1024

// gitRevParse is the git command that resolves a commit.
const gitRevParse = "rev-parse"

// passKey names what a stored pass holds for: one step command on one clean commit of one worktree, against one
// commit of the fetched base branch.
type passKey struct {
	project, host, tree, head, base, step, run string
}

// sameTree reports whether o is a pass of k's worktree.
func (k passKey) sameTree(o passKey) bool {
	return k.project == o.project && k.host == o.host && k.tree == o.tree
}

// Passed remembers, in memory, the verify steps that passed on a clean commit, so a later call on that commit
// (the push guard after fanin_verify, a call after busy) does not run them again (SCENARIOS AW-68). It keeps
// passes only, of one head and base per worktree.
type Passed struct {
	mu   sync.Mutex
	keys []passKey // oldest first
}

// NewPassed returns an empty store.
func NewPassed() *Passed { return &Passed{} }

// add stores k as the newest pass and drops the passes of its worktree on another head or base.
func (p *Passed) add(k passKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = slices.DeleteFunc(p.keys, func(o passKey) bool {
		return o == k || o.sameTree(k) && (o.head != k.head || o.base != k.base)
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

// drop forgets k.
func (p *Passed) drop(k passKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = slices.DeleteFunc(p.keys, func(o passKey) bool { return o == k })
}

// size is the number of stored passes.
func (p *Passed) size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.keys)
}

// treeState is what a verify call read of its worktree: the head commit, whether the tree has no uncommitted or
// untracked change, and the commit of the fetched base branch (empty when unreadable or not asked for).
type treeState struct {
	head, base string
	clean      bool
}

// reusable reports whether a pass may be stored for or read from this state.
func (t treeState) reusable() bool { return t.clean && t.head != "" && t.base != "" }

// tier is one verify call's steps: where they run and the worktree state read last.
type tier struct {
	r     runtime.Runner
	p     config.Project
	tree  string
	env   []string
	owner string
	st    treeState
}

// key is step's pass on the state the tier read last.
func (c *tier) key(step config.VerifyStep) passKey {
	return passKey{project: c.p.Name, host: c.p.Host, tree: c.tree, head: c.st.head, base: c.st.base,
		step: step.Name, run: step.Run}
}

// state reads tree's head and cleanliness when Book or Passed needs them, and for Passed the base commit too. An
// unreadable head or state is an error; an unreadable base only rules out reuse.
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
	dirty, err := git("status", "--porcelain")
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
	return st, nil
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

// settle stores step's pass when the tree was clean and is the same commit against the same base after the
// step as before it; any other outcome forgets the pass of that state. The tier's state becomes the one read now.
func (s *Service) settle(ctx context.Context, c *tier, step config.VerifyStep, outcome faninmcp.Outcome) {
	if s.d.Passed == nil {
		return
	}
	before, key := c.st, c.key(step)
	s.reread(ctx, c)
	if !before.reusable() {
		return
	}
	if outcome == faninmcp.OutcomePass && c.st == before {
		s.d.Passed.add(key)
		return
	}
	s.d.Passed.drop(key)
}
