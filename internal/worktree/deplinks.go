package worktree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// DependencyDirs are the directory names a project's install command fills; a worker must install into them, never
// link them to a directory outside its worktree (SCENARIOS GD-11, SP-33).
var DependencyDirs = []string{"node_modules", "bower_components", ".venv", "venv", "__pypackages__"}

// maxRepairDepth bounds how deep RepairLinks looks for dependency links below the worktree root.
const maxRepairDepth = 4

// ErrRepair is a dependency link that could not be removed or a worktree that could not be read.
var ErrRepair = errors.New("worktree: repair failed")

// IsDependencyDir reports whether name is one of DependencyDirs.
func IsDependencyDir(name string) bool { return slices.Contains(DependencyDirs, name) }

// LinkEscapes reports whether a symlink at link with the given target leads outside the worktree at tree. A target
// of ~ or a variable cannot be resolved here and counts as outside.
func LinkEscapes(tree, link, target string) bool {
	if strings.HasPrefix(target, "~") || strings.HasPrefix(target, "$") {
		return true
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	rel, err := filepath.Rel(filepath.Clean(tree), filepath.Clean(target))
	return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// RepairLinks removes each dependency-dir symlink below tree that leads outside it and returns the paths it
// removed; the worker's install command then fills a real directory. A missing tree has nothing to repair.
func RepairLinks(tree string) ([]string, error) {
	var removed []string
	root := filepath.Clean(tree)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil && path == root && errors.Is(err, fs.ErrNotExist):
			return filepath.SkipAll
		case err != nil:
			return err
		case d.Name() == ".git":
			return filepath.SkipDir
		case d.Type()&fs.ModeSymlink != 0:
			if !IsDependencyDir(d.Name()) {
				return nil
			}
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if !LinkEscapes(root, path, target) {
				return nil
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			removed = append(removed, path)
		case d.IsDir() && IsDependencyDir(d.Name()):
			return filepath.SkipDir
		case d.IsDir() && strings.Count(strings.TrimPrefix(path, root), string(filepath.Separator)) >= maxRepairDepth:
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return removed, fmt.Errorf("%w: worktree %s: %v; remove the dependency links that lead outside it by hand "+
			"(rm <link>) and run the project's install command", ErrRepair, tree, err)
	}
	return removed, nil
}
