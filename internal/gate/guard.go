package gate

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/loosen"
)

// GuardNeedsGo is the last reason of a RED for a diff that loosens a guarded file.
const GuardNeedsGo = "loosens a quality guard; it needs the owner's go for this PR"

// guard holds a PR that changes a file of quality.guard_paths or of the fixed list (SCENARIOS QL-58) when the change
// loosens it or moves the file away. A suppression list is judged by its content, every other file by its diff; an
// unreadable diff or list is an error wrapping ErrUnreadable, never a pass (SCENARIOS QL-6).
func guard(ctx context.Context, r Reader, t Target, files []string,
	patches []forge.FilePatch, head string) (hold, error) {
	changed := guardedFiles(t.GuardPaths, touched(files, patches))
	gone := guardedFiles(t.GuardPaths, oldPaths(patches))
	var lists []string
	fr, canRead := r.(forge.FileReader)
	if canRead {
		for _, f := range changed {
			if loosen.IsSuppressions(f) {
				lists = append(lists, f)
			}
		}
	}
	if len(changed) == 0 && len(gone) == 0 {
		return hold{}, nil
	}
	var found []loosen.Finding
	var regular []string
	for _, f := range lists {
		if why := notRegular(f, files, patches); why != "" {
			found = append(found, loosen.Finding{File: f, Kind: loosen.Ambiguous, Line: why})
			continue
		}
		regular = append(regular, f)
	}
	if len(regular) > 0 {
		byContent, err := guardLists(ctx, r, fr, t, head, regular)
		if err != nil {
			return hold{}, err
		}
		found = append(found, byContent...)
	}
	for _, f := range changed {
		if !slices.Contains(lists, f) && !slices.ContainsFunc(patches, func(p forge.FilePatch) bool { return p.Path == f }) {
			return hold{}, fmt.Errorf("%w: %s#%d changes the guarded file %s, but its diff does not show it", ErrUnreadable,
				t.Repo, t.Number, f)
		}
	}
	found = append(found, judged(t.GuardPaths, patches, lists)...)
	return guardHold(changed, gone, found, patches), nil
}

// ownerFindings turns the green res into one RED with CauseOwner that names the protected files, the owner paths and
// the guard loosenings of the PR, so the owner's go covers everything it releases (SCENARIOS MG-43). A checkable PR
// on the cleared head keeps res (SCENARIOS QL-55).
func ownerFindings(ctx context.Context, r Reader, t Target, res Result) (Result, error) {
	files, err := r.Files(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, fmt.Errorf("%w: files of %s#%d for the guard: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	patches, err := guardPatches(ctx, r, t)
	if err != nil {
		return Result{}, err
	}
	fixed := protectedHold(touched(files, patches), oldPaths(patches))
	var owned hold
	if t.OwnerPathsFile != "" {
		if owned, err = ownerPaths(ctx, r, t, files, oldPaths(patches)); err != nil {
			return Result{}, err
		}
	}
	loosened, err := guard(ctx, r, t, files, patches, res.Head)
	if err != nil {
		return Result{}, err
	}
	return fixed.join(owned).join(loosened).result(res, t.GuardCleared), nil
}

// guardPatches reads the PR's diff.
func guardPatches(ctx context.Context, r Reader, t Target) ([]forge.FilePatch, error) {
	pr, ok := r.(forge.Patches)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot read PR diffs, which the check of the "+
			"protected paths needs",
			ErrUnreadable, t.Repo)
	}
	patches, err := pr.Patches(ctx, t.Repo, t.Number)
	if err != nil {
		return nil, fmt.Errorf("%w: diff of %s#%d for the guard: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	return patches, nil
}

// notRegular says why list cannot be judged by its content, empty when it can: a forge read follows a symlink to a
// file the guard does not hold.
func notRegular(list string, files []string, patches []forge.FilePatch) string {
	for dir := path.Dir(list); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if slices.Contains(files, dir) {
			return dir + " above the suppression list is now a file or symlink"
		}
	}
	inDiff := false
	for _, p := range patches {
		if p.Path != list {
			continue
		}
		if p.Irregular {
			return "the suppression list is or was no regular file"
		}
		if p.ModeUnknown {
			return "the diff does not show whether the suppression list is a regular file"
		}
		inDiff = true
	}
	if !inDiff {
		return "the suppression list is missing from the diff"
	}
	return ""
}

// guardLists judges the suppression lists by their content at the PR's merge base and at head.
func guardLists(ctx context.Context, r Reader, fr forge.FileReader, t Target, head string,
	lists []string) ([]loosen.Finding, error) {
	mb, ok := r.(forge.MergeBases)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot name the merge base of a PR, which a guarded suppression "+
			"list needs", ErrUnreadable, t.Repo)
	}
	base, err := mb.MergeBase(ctx, t.Repo, t.Number, head)
	if err != nil {
		return nil, fmt.Errorf("%w: merge base of %s#%d for the guard: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	var found []loosen.Finding
	for _, f := range lists {
		before, err := listAt(ctx, fr, t.Repo, base, f)
		if err != nil {
			return nil, err
		}
		after, err := listAt(ctx, fr, t.Repo, head, f)
		if err != nil {
			return nil, err
		}
		if before == nil && after == nil {
			return nil, fmt.Errorf("%w: %s#%d changes %s, but %s has it neither at the merge base %s nor at the head %s",
				ErrUnreadable, t.Repo, t.Number, f, t.Repo, base, head)
		}
		found = append(found, loosen.Suppressions(f, before, after)...)
	}
	return found, nil
}

// listAt reads file at ref; nil means ref has no such file, an empty file is not nil.
func listAt(ctx context.Context, fr forge.FileReader, repo, ref, file string) ([]byte, error) {
	body, err := fr.File(ctx, repo, ref, file)
	switch {
	case errors.Is(err, forge.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("%w: suppression list %s of %s at %s: %w", ErrUnreadable, file, repo, ref, err)
	case body == nil:
		return []byte{}, nil
	}
	return body, nil
}
