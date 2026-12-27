//go:build integration

package realgit

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
)

// headPRs answers every PR as an open one of headRepo at the head its number names.
type headPRs struct {
	headRepo string
	heads    map[int]string
}

func (h headPRs) PushPR(_ context.Context, _ config.Project, _ string, pr int) (forge.PR, error) {
	return forge.PR{Repo: "acme/widget", Number: pr, HeadRepo: h.headRepo, State: forge.StateOpen, HeadBranch: "feat",
		HeadSHA: h.heads[pr]}, nil
}

// see SCENARIOS MG-57
func TestPushRefOnRealGit(t *testing.T) {
	const ref = "refs/heads/" + string(forge.RefFull)
	m := newEditedMerges(t, "", "ONE\nedited\n")
	p := config.Project{Name: "alpha", Path: m.tree, Base: "main"}
	m.git(m.tree, "push", "-q", "origin", m.goHead+":refs/heads/one")
	heads := map[int]string{1: m.goHead, 2: m.edited, 3: m.clean}
	push := func(headRepo string, pr int, expect string) error {
		m.own.PRs = headPRs{headRepo: headRepo, heads: heads}
		return sched.GitBranchWork{Runner: exec.Runner{}, Own: &m.own}.PushRef(t.Context(), p, sched.RefPush{Ref: forge.RefFull,
			Commit: heads[pr], Expect: expect, Heads: []sched.PRHead{{Number: pr, Head: heads[pr]}}})
	}
	onRef := func() string { return m.git(m.origin, "for-each-ref", "--format=%(objectname)", ref) }

	if err := push("worker/widget", 1, ""); !errors.Is(err, forge.ErrForkHead) || onRef() != "" {
		t.Errorf("MG-57: push of a fork's head = %v with %q on the ref; want %v and no ref", err, onRef(), forge.ErrForkHead)
	}
	if err := push("acme/widget", 1, ""); err != nil || onRef() != m.goHead {
		t.Errorf("MG-57: first push = %v with %q on the ref; want %s", err, onRef(), m.goHead)
	}
	if err := push("acme/widget", 2, ""); !errors.Is(err, sched.ErrPushRejected) || onRef() != m.goHead {
		t.Errorf("MG-57: push that expects no ref = %v with %q on it; want %v and %s", err, onRef(), sched.ErrPushRejected, m.goHead)
	}
	if err := push("acme/widget", 2, m.goHead); err != nil || onRef() != m.edited {
		t.Errorf("MG-57: push over the expected commit = %v with %q on the ref; want %s", err, onRef(), m.edited)
	}
	// clean does not descend from edited, so only the lease lets it replace that commit.
	if err := push("acme/widget", 3, m.edited); err != nil || onRef() != m.clean {
		t.Errorf("MG-57: push of a commit off the old one = %v with %q on the ref; want %s", err, onRef(), m.clean)
	}
	if err := push("acme/widget", 1, m.edited); !errors.Is(err, sched.ErrPushRejected) || onRef() != m.clean {
		t.Errorf("MG-57: push with a stale lease = %v with %q on the ref; want %v and %s", err, onRef(), sched.ErrPushRejected, m.clean)
	}
}

// see SCENARIOS MG-58
func TestPredictTreeOnRealGit(t *testing.T) {
	m := newEditedMerges(t, "", "ONE\nedited\n")
	p := config.Project{Name: "alpha", Path: m.tree, Base: "main"}
	base := m.git(m.origin, "rev-parse", "main")
	predict := func(head string) (string, error) {
		return sched.GitBranchWork{Runner: exec.Runner{}, Own: &m.own}.PredictTree(t.Context(), p, base, head)
	}
	tree, err := predict(m.goHead)
	m.git(m.tree, "checkout", "-q", "-B", "landed", base)
	m.git(m.tree, "merge", "-q", "--squash", m.goHead)
	m.git(m.tree, "commit", "-q", "-m", "squash")
	if landed := m.git(m.tree, "rev-parse", "HEAD^{tree}"); err != nil || tree != landed {
		t.Errorf("MG-58: PredictTree = %q, %v; want the tree of the squash merge %s", tree, err, landed)
	}
	m.git(m.tree, "checkout", "-q", "-B", "clash", base+"^")
	m.commit(m.tree, "a.txt", "one\n2\n3\n4\n5\n6\n7\n8\nother\n")
	m.git(m.tree, "push", "-q", "origin", "clash")
	if tree, err := predict(m.git(m.tree, "rev-parse", "HEAD")); tree != "" || !errors.Is(err, sched.ErrMergeConflicts) {
		t.Errorf("MG-58: PredictTree of a conflict = %q, %v; want %v", tree, err, sched.ErrMergeConflicts)
	}
	if tree, err := predict("dddddddddddddddddddddddddddddddddddddddd"); tree != "" || err == nil || errors.Is(err, sched.ErrMergeConflicts) {
		t.Errorf("MG-58: PredictTree of an unknown commit = %q, %v; want an error that is no conflict", tree, err)
	}
}
