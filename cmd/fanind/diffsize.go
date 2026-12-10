package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

const (
	patchAdded   = "+"
	patchRemoved = "-"
)

// DiffLines counts the added and removed lines of PR pr of p (SCENARIOS SF-43).
func (f *forges) DiffLines(ctx context.Context, p config.Project, pr int) (int, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return 0, err
	}
	pa, ok := client.(forge.Patches)
	if !ok {
		return 0, fmt.Errorf("%w: the forge of %s cannot read the diff of a pull request", forge.ErrInvalidRequest, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return 0, err
	}
	files, err := pa.Patches(ctx, repo, pr)
	if err != nil {
		return 0, fmt.Errorf("read the diff of %s#%d: %w", p.Name, pr, err)
	}
	return countPatchLines(files), nil
}

// countPatchLines counts the changed lines of the hunks; a forge patch holds hunks without file headers.
func countPatchLines(files []forge.FilePatch) int {
	n := 0
	for _, fp := range files {
		for _, l := range strings.Split(fp.Patch, "\n") {
			if strings.HasPrefix(l, patchAdded) || strings.HasPrefix(l, patchRemoved) {
				n++
			}
		}
	}
	return n
}
