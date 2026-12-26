package gate

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/forge"
)

// readPatches reads the PR's diff for the named check. For a diff the forge refuses for its size it answers the
// complete file list as patches without hunks and sets listed, so a guarded file still holds the PR (SCENARIOS QL-64).
func readPatches(
	ctx context.Context, r Reader, t Target, check string,
) (patches []forge.FilePatch, listed bool, err error) {
	pr, ok := r.(forge.Patches)
	if !ok {
		return nil, false, fmt.Errorf("%w: the forge of %s cannot read PR diffs, which %s needs",
			ErrUnreadable, t.Repo, check)
	}
	patches, err = pr.Patches(ctx, t.Repo, t.Number)
	if err == nil {
		return patches, false, nil
	}
	err = fmt.Errorf("%w: diff of %s#%d for %s: %w", ErrUnreadable, t.Repo, t.Number, check, err)
	cf, ok := r.(forge.CompleteFiles)
	if !ok || !errors.Is(err, forge.ErrTooLarge) {
		return nil, false, err
	}
	changes, listErr := cf.CompleteFiles(ctx, t.Repo, t.Number)
	if listErr != nil {
		return nil, false, fmt.Errorf("%w; its complete file list: %w", err, listErr)
	}
	if len(changes) == 0 {
		return nil, false, fmt.Errorf("%w; its complete file list is empty", err)
	}
	patches = make([]forge.FilePatch, 0, len(changes))
	for _, c := range changes {
		patches = append(patches, forge.FilePatch{Path: c.Path, From: c.From, ModeUnknown: true})
	}
	return patches, true, nil
}
