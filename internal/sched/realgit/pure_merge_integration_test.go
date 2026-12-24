//go:build integration

// Package realgit holds internal/sched's tests on real git, apart so that `make integration` does not run the whole
// sched suite for them.
package realgit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
)

// forgeBase is the forge's view of the base: the main branch of the real origin at this path.
type forgeBase string

func (f forgeBase) OnBase(ctx context.Context, p config.Project, commit string) (bool, error) {
	_, err := exec.Runner{}.Run(ctx, runtime.Cmd{Argv: []string{"git", "-C", string(f), "merge-base", "--is-ancestor",
		commit, "refs/heads/" + p.Base}, Timeout: runtime.GitTimeout})
	var exit *runtime.ExitError
	if errors.As(err, &exit) {
		return false, nil // git exits 1 for no ancestor and 128 for a commit the origin does not have
	}
	return err == nil, err
}

// see SCENARIOS MG-43
func TestPureMergeOnRealGit(t *testing.T) {
	origin, tree := filepath.Join(t.TempDir(), "origin"), filepath.Join(t.TempDir(), "tree")
	git := func(dir string, args ...string) string {
		t.Helper()
		res, err := exec.Runner{}.Run(t.Context(), runtime.Cmd{Argv: append([]string{"git", "-C", dir, "-c", "user.name=t",
			"-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...), Timeout: runtime.GitTimeout})
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(res.Stdout))
	}
	commit := func(dir, file, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(dir, "add", file)
		git(dir, "commit", "-q", "-m", "change "+file)
	}
	if err := os.Mkdir(origin, 0o700); err != nil {
		t.Fatal(err)
	}
	git(origin, "init", "-q", "-b", "main")
	commit(origin, "a.txt", "one\n")
	git(origin, "clone", "-q", origin, tree)
	git(tree, "checkout", "-q", "-b", "feat")
	commit(tree, "feat.txt", "feat\n")
	goHead := git(tree, "rev-parse", "HEAD")
	commit(origin, "main.txt", "main\n")
	git(tree, "fetch", "-q", "origin")
	git(tree, "merge", "-q", "--no-edit", "origin/main")
	pure := git(tree, "rev-parse", "HEAD")
	commit(tree, "feat.txt", "edited by hand\n")
	edited := git(tree, "commit-tree", "HEAD^{tree}", "-p", pure+"^1", "-p", pure+"^2", "-m", "merge with an edit")

	git(tree, "push", "-q", "origin", pure+":refs/heads/pure", edited+":refs/heads/edited")
	own := &sched.OwnRepos{Runner: exec.Runner{}, Dir: filepath.Join(t.TempDir(), "own"), Base: forgeBase(origin)}
	for _, tc := range []struct {
		name, commit, parent string
		want                 error
	}{
		{"a_merge_with_a_hand_edit_is_not_pure", edited, "", sched.ErrNotPure},
		{"the_merge_git_made_is_pure", pure, goHead, nil},
	} {
		t.Run("MG-43_"+tc.name, func(t *testing.T) {
			parent, err := sched.GitBranchWork{Runner: exec.Runner{}, Own: own}.PureMerge(t.Context(),
				config.Project{Name: "alpha", Path: tree, Base: "main"}, tc.commit)
			if !errors.Is(err, tc.want) || parent != tc.parent {
				t.Errorf("PureMerge = %q, %v; want %q, %v", parent, err, tc.parent, tc.want)
			}
		})
	}
}

// editedMerges is an origin whose branch feat holds a merge of main, once as git makes it (clean) and once edited, and
// a worker's clone of it on feat; both sides changed a.txt, so a merge driver for it runs.
type editedMerges struct {
	t             *testing.T
	origin, tree  string
	goHead        string
	clean, edited string
	own           sched.OwnRepos
}

func (m *editedMerges) git(dir string, args ...string) string {
	m.t.Helper()
	res, err := exec.Runner{}.Run(m.t.Context(), runtime.Cmd{Argv: append([]string{"git", "-C", dir, "-c", "user.name=t",
		"-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...), Timeout: runtime.GitTimeout})
	if err != nil {
		m.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(res.Stdout))
}

func (m *editedMerges) write(path, text string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m *editedMerges) commit(dir, file, text string) {
	m.t.Helper()
	m.write(filepath.Join(dir, file), text)
	m.git(dir, "add", file)
	m.git(dir, "commit", "-q", "-m", "change "+file)
}

func newEditedMerges(t *testing.T, attributes, edit string) *editedMerges {
	t.Helper()
	m := &editedMerges{t: t, origin: filepath.Join(t.TempDir(), "origin"), tree: filepath.Join(t.TempDir(), "tree"),
		own: sched.OwnRepos{Runner: exec.Runner{}, Dir: filepath.Join(t.TempDir(), "own")}}
	m.own.Base = forgeBase(m.origin)
	if err := os.Mkdir(m.origin, 0o700); err != nil {
		t.Fatal(err)
	}
	m.git(m.origin, "init", "-q", "-b", "main")
	m.commit(m.origin, ".gitattributes", attributes)
	m.commit(m.origin, "a.txt", "one\n2\n3\n4\n5\n6\n7\n8\nnine\n")
	m.git(m.origin, "clone", "-q", m.origin, m.tree)
	m.git(m.tree, "checkout", "-q", "-b", "feat")
	m.commit(m.tree, "a.txt", "ONE\n2\n3\n4\n5\n6\n7\n8\nnine\n")
	m.goHead = m.git(m.tree, "rev-parse", "HEAD")
	m.commit(m.origin, "a.txt", "one\n2\n3\n4\n5\n6\n7\n8\nNINE\n")
	m.git(m.tree, "fetch", "-q", "origin")
	m.git(m.tree, "merge", "-q", "--no-edit", "origin/main")
	m.clean = m.git(m.tree, "rev-parse", "HEAD")
	m.write(filepath.Join(m.tree, "a.txt"), edit)
	m.git(m.tree, "commit", "-q", "-a", "--amend", "-m", "merge main")
	m.edited = m.git(m.tree, "rev-parse", "HEAD")
	m.git(m.tree, "push", "-q", "origin", "feat", m.clean+":refs/heads/clean")
	return m
}

// see SCENARIOS MG-43
func TestPureMergeIgnoresTheWorkersRepo(t *testing.T) {
	const edit = "ONE\nadded by hand\nNINE\n"
	ours := "ONE\n2\n3\n4\n5\n6\n7\n8\nnine\n"
	for _, tc := range []struct {
		name, attributes, edit string
		tamper                 func(m *editedMerges)
	}{
		{"a_merge_driver_in_the_repo's_config_and_info_attributes", "", edit, func(m *editedMerges) {
			forged := filepath.Join(m.t.TempDir(), "forged")
			m.write(forged, edit)
			m.git(m.tree, "config", "merge.forge.driver", "cp "+forged+" %A")
			m.write(filepath.Join(m.tree, ".git", "info", "attributes"), "a.txt merge=forge\n")
		}},
		{"a_replace_ref_from_the_edited_to_the_clean_merge", "", edit, func(m *editedMerges) {
			m.git(m.tree, "replace", m.edited, m.clean)
		}},
		{"an_ours_driver_named_by_the_tree's_attributes", "a.txt merge=ours\n", ours, func(m *editedMerges) {
			m.git(m.tree, "config", "merge.ours.driver", "true")
			m.write(filepath.Join(m.tree, ".git", "info", "attributes"), "a.txt merge=ours\n")
		}},
	} {
		t.Run("MG-43_"+tc.name+"_makes_no_edited_merge_pure", func(t *testing.T) {
			m := newEditedMerges(t, tc.attributes, tc.edit)
			tc.tamper(m)
			if parent, err := m.judge(m.edited); !errors.Is(err, sched.ErrNotPure) || parent != "" {
				t.Errorf("PureMerge of the edited merge = %q, %v; want %v", parent, err, sched.ErrNotPure)
			}
			if parent, err := m.judge(m.clean); err != nil || parent != m.goHead {
				t.Errorf("PureMerge of the clean merge = %q, %v; want %q", parent, err, m.goHead)
			}
		})
	}
}

// see SCENARIOS MG-43
func TestPureMergeIgnoresARewrittenOrigin(t *testing.T) {
	t.Run("MG-43_a_clean_merge_of_a_forged_base_is_not_pure", func(t *testing.T) {
		m := newEditedMerges(t, "", "ONE\nedited\n")
		forged := filepath.Join(t.TempDir(), "forged")
		m.git(m.tree, "clone", "-q", "--bare", m.origin, forged)
		m.git(m.tree, "checkout", "-q", "-b", "forged-main", "origin/main")
		m.commit(m.tree, "evil.txt", "never on the base\n")
		m.git(m.tree, "push", "-q", forged, "HEAD:refs/heads/main")
		m.git(m.tree, "config", "remote.origin.url", forged)
		m.git(m.tree, "config", "remote.origin.pushurl", m.origin)
		m.git(m.tree, "fetch", "-q", "origin")
		m.git(m.tree, "checkout", "-q", "-b", "caught-up", m.goHead)
		m.git(m.tree, "merge", "-q", "--no-edit", "origin/main")
		merge := m.git(m.tree, "rev-parse", "HEAD")
		m.git(m.tree, "push", "-q", "origin", "HEAD:refs/heads/feat", "--force")
		m.git(m.tree, "push", "-q", forged, "HEAD:refs/heads/feat", "--force")
		if parent, err := m.judge(merge); !errors.Is(err, sched.ErrNotPure) || parent != "" {
			t.Errorf("PureMerge of the forged base = %q, %v; want %v", parent, err, sched.ErrNotPure)
		}
		if parent, err := m.judge(m.clean); err != nil || parent != m.goHead {
			t.Errorf("PureMerge of the real base = %q, %v; want %q", parent, err, m.goHead)
		}
	})
}

func (m *editedMerges) judge(commit string) (string, error) {
	return sched.GitBranchWork{Runner: exec.Runner{}, Own: &m.own}.PureMerge(m.t.Context(),
		config.Project{Name: "alpha", Path: m.tree, Base: "main"}, commit)
}
