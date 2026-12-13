package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// symlink makes link point at target, creating link's parent.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestLinkEscapes(t *testing.T) {
	tests := []struct {
		name, link, target string
		want               bool
	}{
		{"SP-33_an_absolute_target_outside_escapes", "/w/a/node_modules", "/srv/main/node_modules", true},
		{"SP-33_a_relative_target_above_the_tree_escapes", "/w/a/node_modules", "../../main/node_modules", true},
		{"SP-33_a_home_target_escapes", "/w/a/node_modules", "~/cache/node_modules", true},
		{"SP-33_a_variable_target_escapes", "/w/a/node_modules", "$CACHE/node_modules", true},
		{"SP-33_a_target_inside_the_tree_stays", "/w/a/node_modules", "/w/a/packages/x/node_modules", false},
		{"SP-33_a_relative_target_inside_the_tree_stays", "/w/a/app/node_modules", "../node_modules", false},
		{"SP-33_a_sibling_with_the_same_prefix_escapes", "/w/a/node_modules", "/w/a-old/node_modules", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := LinkEscapes("/w/a", tc.link, tc.target); got != tc.want {
				t.Errorf("LinkEscapes(%q, %q) = %v, want %v", tc.link, tc.target, got, tc.want)
			}
		})
	}
}

func TestIsDependencyDir(t *testing.T) {
	for _, name := range []string{"node_modules", ".venv", "venv"} {
		if !IsDependencyDir(name) {
			t.Errorf("IsDependencyDir(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"src", "node_modules.bak", ""} {
		if IsDependencyDir(name) {
			t.Errorf("IsDependencyDir(%q) = true, want false", name)
		}
	}
}

func TestRepairLinks(t *testing.T) {
	t.Run("SP-33_a_dependency_link_to_outside_the_tree_is_removed", func(t *testing.T) {
		tree, outside := t.TempDir(), t.TempDir()
		symlink(t, outside, filepath.Join(tree, "node_modules"))
		symlink(t, outside, filepath.Join(tree, "web", ".venv"))
		got, err := RepairLinks(tree)
		if err != nil {
			t.Fatalf("RepairLinks = %v, want nil", err)
		}
		want := []string{filepath.Join(tree, "node_modules"), filepath.Join(tree, "web", ".venv")}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("removed = %v, want %v", got, want)
		}
		for _, p := range want {
			if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Lstat(%s) = %v, want not exist", p, err)
			}
		}
		if _, err := os.Stat(outside); err != nil {
			t.Errorf("the link's target is gone: %v", err)
		}
	})
	t.Run("SP-33_a_link_inside_the_tree_and_a_real_directory_stay", func(t *testing.T) {
		tree := t.TempDir()
		if err := os.MkdirAll(filepath.Join(tree, "app", "node_modules", "pkg"), 0o755); err != nil {
			t.Fatal(err)
		}
		symlink(t, filepath.Join("..", "app", "node_modules"), filepath.Join(tree, "lib", "node_modules"))
		got, err := RepairLinks(tree)
		if err != nil || len(got) != 0 {
			t.Fatalf("RepairLinks = %v, %v, want nothing removed", got, err)
		}
		if _, err := os.Lstat(filepath.Join(tree, "lib", "node_modules")); err != nil {
			t.Errorf("the inside link is gone: %v", err)
		}
	})
	t.Run("SP-33_a_link_that_is_no_dependency_dir_stays", func(t *testing.T) {
		tree := t.TempDir()
		symlink(t, t.TempDir(), filepath.Join(tree, "data"))
		if got, err := RepairLinks(tree); err != nil || len(got) != 0 {
			t.Fatalf("RepairLinks = %v, %v, want nothing removed", got, err)
		}
	})
	t.Run("SP-33_a_missing_tree_is_nothing_to_repair", func(t *testing.T) {
		if got, err := RepairLinks(filepath.Join(t.TempDir(), "gone")); err != nil || len(got) != 0 {
			t.Fatalf("RepairLinks = %v, %v, want nothing", got, err)
		}
	})
	t.Run("SP-33_a_link_that_cannot_be_removed_is_an_error_naming_it", func(t *testing.T) {
		tree := t.TempDir()
		link := filepath.Join(tree, "sub", "node_modules")
		symlink(t, t.TempDir(), link)
		if err := os.Chmod(filepath.Dir(link), 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Dir(link), 0o755) })
		if os.Geteuid() == 0 {
			t.Skip("root removes anything")
		}
		_, err := RepairLinks(tree)
		if !errors.Is(err, ErrRepair) {
			t.Errorf("RepairLinks = %v, want ErrRepair", err)
		}
	})
}

func TestPrepareRepairsTheReusedWorktree(t *testing.T) {
	t.Run("SP-33_a_follow_up_run_gets_its_outside_dependency_link_removed", func(t *testing.T) {
		dir := t.TempDir()
		symlink(t, t.TempDir(), filepath.Join(dir, "node_modules"))
		p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
		r := testutil.NewRecordingRunner(t)
		r.Expect(git("worktree", "list", "--porcelain"), testutil.Reply{Stdout: listing([2]string{dir, branch})})
		if err := New(r).Prepare(t.Context(), p, Tree{Path: dir, Branch: branch}); err != nil {
			t.Fatalf("Prepare = %v, want nil", err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "node_modules")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Lstat(node_modules) = %v, want not exist", err)
		}
		r.Done()
	})
}
