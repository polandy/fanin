package gate

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/loosen"
	"github.com/polandy/fanin/internal/scope"
)

// GuardNeedsGo is the last reason of a RED for a diff that loosens a guarded file.
const GuardNeedsGo = "loosens a quality guard; it needs the owner's go for this PR"

// guard turns the green res into a RED with CauseOwner when the PR changes a guarded file and the change loosens it.
// A suppression list is judged by its content, every other file by its diff; an unreadable diff or list is an error
// wrapping ErrUnreadable, never a pass (SCENARIOS QL-6).
func guard(ctx context.Context, r Reader, t Target, files []string,
	patches []forge.FilePatch, res Result) (Result, error) {
	changed := scope.Inside(t.GuardPaths, files)
	gone := scope.Inside(t.GuardPaths, oldPaths(patches))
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
		return res, nil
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
		byContent, err := guardLists(ctx, r, fr, t, res.Head, regular)
		if err != nil {
			return Result{}, err
		}
		found = append(found, byContent...)
	}
	in := make([]loosen.Patch, 0, len(patches))
	for _, p := range patches {
		if !slices.Contains(lists, p.Path) {
			in = append(in, loosen.Patch{File: p.Path, Patch: p.Patch})
		}
	}
	found = append(found, loosen.Guarded(t.GuardPaths, in)...)
	if len(found) == 0 && len(gone) == 0 {
		return res, nil
	}
	reasons := make([]string, 0, len(gone)+len(found)+1)
	for _, f := range gone {
		reasons = append(reasons, "guarded file "+f+": moved away")
	}
	for _, f := range found {
		reasons = append(reasons, fmt.Sprintf("guarded file %s: %s: %s", f.File, f.Kind, f.Line))
	}
	out := red(CauseOwner, append(reasons, GuardNeedsGo)...)
	out.Head = res.Head
	return out, nil
}

// ownerFindings turns the green res into one RED with CauseOwner that names both the owner paths and the guard
// loosenings of the PR, so the owner's go covers everything it releases (SCENARIOS MG-43).
func ownerFindings(ctx context.Context, r Reader, t Target, res Result) (Result, error) {
	files, err := r.Files(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, fmt.Errorf("%w: files of %s#%d for the guard: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	patches, err := guardPatches(ctx, r, t)
	if err != nil {
		return Result{}, err
	}
	owned, loosened := res, res
	if t.OwnerPathsFile != "" {
		if owned, err = ownerPaths(ctx, r, t, slices.Concat(files, oldPaths(patches)), res); err != nil {
			return Result{}, err
		}
	}
	if len(t.GuardPaths) > 0 {
		if loosened, err = guard(ctx, r, t, files, patches, res); err != nil {
			return Result{}, err
		}
	}
	switch {
	case owned.Verdict.IsGreen():
		return loosened, nil
	case !loosened.Verdict.IsGreen():
		owned.Reasons = append(owned.Reasons, loosened.Reasons...)
	}
	return owned, nil
}

// guardPatches reads the PR's diff.
func guardPatches(ctx context.Context, r Reader, t Target) ([]forge.FilePatch, error) {
	pr, ok := r.(forge.Patches)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot read PR diffs, which quality.guard_paths and "+
			"gate.owner_paths_file need",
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
