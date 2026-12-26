//go:build integration

package review_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/review"
)

// put commits one file with content and message, and returns the commit.
func (r orderRepo) put(message string, files map[string]string) string {
	r.t.Helper()
	for f, content := range files {
		p := filepath.Join(r.dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", message)
	return r.head()
}

// TestPushOrderRealGitGD16 covers SCENARIOS GD-16 on a real history: only the proved commit leaves the order.
func TestPushOrderRealGitGD16(t *testing.T) {
	const a, b = "func A() int {\n\treturn 1\n}\n", "func B() int {\n\treturn 2\n}\n"
	r := newOrderRepo(t)
	r.git("checkout", "-q", baseBranch)
	r.put("feat: x", map[string]string{srcFile: "package x\n\n" + a + "\n" + b})
	r.publish()
	r.git("checkout", "-q", "-B", headBranch)
	order := func() *review.BrokenOrder {
		t.Helper()
		got, err := review.PushOrder(context.Background(), gitRunner{}, review.Request{Project: project, Dir: r.dir,
			Head: r.head()}, baseBranch, nil)
		if err != nil {
			t.Fatalf("PushOrder: %v", err)
		}
		return got
	}
	r.put("refactor: move A\n\n"+pureMoveLine, map[string]string{srcFile: "package x\n\n" + b, yFile: "package x\n\n" + a})
	if got := order(); got != nil {
		t.Fatalf("the order of a pure move = %+v, want it exempt", got)
	}
	sha := r.put("fix: B\n\n"+pureMoveLine, map[string]string{srcFile: "package x\n\nfunc B() int {\n\treturn 3\n}\n"})
	if got := order(); got == nil || got.Commit != sha[:12] || got.Note == "" {
		t.Errorf("the order with a code change after the move = %+v, want %s broken with a note", got, sha[:12])
	}
}

// blobOf writes content as a blob and returns its id.
func (r orderRepo) blobOf(content string) string {
	r.t.Helper()
	p := filepath.Join(r.t.TempDir(), "blob")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return r.git("hash-object", "-w", p)
}

// TestPushOrderReplaceRefGD16 covers SCENARIOS GD-16: a local replace ref of a blob or a commit changes nothing the
// proof reads, so a code change it makes look like a pure move stays refused.
func TestPushOrderReplaceRefGD16(t *testing.T) {
	const a, b = "func A() int {\n\treturn 1\n}\n", "func B() int {\n\treturn 2\n}\n"
	const b3 = "func B() int {\n\treturn 3\n}\n"
	setup := func(t *testing.T) orderRepo {
		t.Helper()
		r := newOrderRepo(t)
		r.git("checkout", "-q", baseBranch)
		r.put("feat: x", map[string]string{srcFile: "package x\n\n" + a + "\n" + b})
		r.publish()
		r.git("checkout", "-q", "-B", headBranch)
		return r
	}
	order := func(t *testing.T, r orderRepo) *review.BrokenOrder {
		t.Helper()
		got, err := review.PushOrder(context.Background(), gitRunner{}, review.Request{Project: project, Dir: r.dir,
			Head: r.head()}, baseBranch, nil)
		if err != nil {
			t.Fatalf("PushOrder: %v", err)
		}
		return got
	}
	t.Run("GD-16_a_replaced_blob", func(t *testing.T) {
		r := setup(t)
		msg := "refactor: x\n\n" + pureMoveLine
		sha := r.put(msg, map[string]string{srcFile: "package x\n\n" + a + "\n" + b3, yFile: "package x\n\n" + b})
		fake := r.blobOf("package x\n\n" + a)
		r.git("replace", r.git("rev-parse", sha+":"+srcFile), fake)
		if got := order(t, r); got == nil || got.Commit != sha[:12] {
			t.Errorf("the order with a replaced blob = %+v, want %s broken", got, sha[:12])
		}
	})
	t.Run("GD-16_a_replaced_commit", func(t *testing.T) {
		r := setup(t)
		msg := "refactor: x\n\n" + pureMoveLine
		r.git("checkout", "-q", "-b", "side")
		move := r.put(msg, map[string]string{srcFile: "package x\n\n" + b, yFile: "package x\n\n" + a})
		r.git("checkout", "-q", headBranch)
		sha := r.put(msg, map[string]string{srcFile: "package x\n\n" + a + "\n" + b3, yFile: "package x\n\n" + b})
		r.git("replace", sha, move)
		if got := order(t, r); got == nil || got.Commit != sha[:12] {
			t.Errorf("the order with a replaced commit = %+v, want %s broken", got, sha[:12])
		}
	})
}
