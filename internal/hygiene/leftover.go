package hygiene

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// ErrFiles is the changed files of a PR, or a file of its base, the forge would not give.
var ErrFiles = errors.New("hygiene: read files failed")

// maxLeftovers caps the files one leftover violation names.
const maxLeftovers = 20

// Files lists the changed files of a PR and reads a file at a ref; a missing file is forge.ErrNotFound.
type Files interface {
	Files(ctx context.Context, repo string, number int) ([]string, error)
	File(ctx context.Context, repo, ref, path string) ([]byte, error)
}

var (
	// artefactDirs are the folders of screenshots and logs a run leaves behind; every file in them is a leftover.
	artefactDirs = []string{".shots", "shots", ".screenshots", ".logs"}
	// toolDirs are the folders of editors and the OS.
	toolDirs = []string{".idea", ".vs", "__MACOSX"}
	// leftoverNames are glob patterns of file names editors, merges and the OS leave.
	leftoverNames = []string{".DS_Store", "Thumbs.db", "desktop.ini", "*~", "*.swp", "*.swo", "*.orig", "*.rej"}
)

// fixtureDir is Go's folder of test fixtures, where a leftover name is used on purpose.
const fixtureDir = "testdata"

// leftover reports whether file looks checked in by accident: a screenshot or log folder, or an editor or OS leftover
// (SCENARIOS SC-63).
func leftover(file string) bool {
	segs := strings.Split(file, "/")
	for _, d := range segs[:len(segs)-1] {
		if slices.Contains(artefactDirs, d) || slices.Contains(toolDirs, d) {
			return true
		}
	}
	if slices.Contains(segs[:len(segs)-1], fixtureDir) {
		return false
	}
	name := segs[len(segs)-1]
	return slices.ContainsFunc(leftoverNames, func(p string) bool {
		ok, err := path.Match(p, name)
		return err == nil && ok
	})
}

// leftovers names the PR files that look checked in by accident and are not on the base branch, in a project whose
// allowed_paths are a hint; a list or base file that cannot be read is an error (SCENARIOS SC-63).
func (t Tidy) leftovers(ctx context.Context, req Request) ([]string, error) {
	if req.Project.ScopeMode != config.ScopeAdvise {
		return nil, nil
	}
	if t.Files == nil {
		return nil, fmt.Errorf("%w: project %s sets scope_mode advise but the forge cannot read files; use the github or "+
			"gitea forge", ErrFiles, req.Project.Name)
	}
	files, err := t.Files.Files(ctx, req.Repo, req.Head.Number)
	if err != nil {
		return nil, fmt.Errorf("%w: %s#%d: %w; retry or check the forge token", ErrFiles, req.Repo, req.Head.Number, err)
	}
	var found []string
	for _, f := range files {
		if !leftover(f) {
			continue
		}
		if len(found) == maxLeftovers {
			break
		}
		_, err := t.Files.File(ctx, req.Repo, req.Project.Base, f)
		if err == nil {
			continue
		}
		if !errors.Is(err, forge.ErrNotFound) {
			return nil, fmt.Errorf("%w: %s of %s on %s: %w; retry or check the forge token", ErrFiles, f, req.Repo,
				req.Project.Base, err)
		}
		found = append(found, f)
	}
	if len(found) == 0 {
		return nil, nil
	}
	return []string{fmt.Sprintf("These files look checked in by accident (screenshots, logs, editor or OS leftovers): %s; "+
		"remove them from the branch with git rm --cached, commit and push.", strings.Join(found, ", "))}, nil
}
