package gate

import (
	"context"
	"errors"
	"fmt"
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
func guard(ctx context.Context, r Reader, t Target, files []string, res Result) (Result, error) {
	changed := scope.Inside(t.GuardPaths, files)
	var lists []string
	fr, canRead := r.(forge.FileReader)
	if canRead {
		for _, f := range changed {
			if loosen.IsSuppressions(f) {
				lists = append(lists, f)
			}
		}
	}
	var found []loosen.Finding
	if len(lists) > 0 {
		var err error
		if found, err = guardLists(ctx, r, fr, t, res.Head, lists); err != nil {
			return Result{}, err
		}
	}
	if len(changed) > len(lists) {
		byLine, err := guardDiff(ctx, r, t, lists)
		if err != nil {
			return Result{}, err
		}
		found = append(found, byLine...)
	}
	if len(found) == 0 {
		return res, nil
	}
	reasons := make([]string, 0, len(found)+1)
	for _, f := range found {
		reasons = append(reasons, fmt.Sprintf("guarded file %s: %s: %s", f.File, f.Kind, f.Line))
	}
	out := red(CauseOwner, append(reasons, GuardNeedsGo)...)
	out.Head = res.Head
	return out, nil
}

// guardDiff judges the PR's diff line by line, without the files of judged.
func guardDiff(ctx context.Context, r Reader, t Target, judged []string) ([]loosen.Finding, error) {
	pr, ok := r.(forge.Patches)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot read PR diffs, which quality.guard_paths needs",
			ErrUnreadable, t.Repo)
	}
	patches, err := pr.Patches(ctx, t.Repo, t.Number)
	if err != nil {
		return nil, fmt.Errorf("%w: diff of %s#%d for the guard: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	in := make([]loosen.Patch, 0, len(patches))
	for _, p := range patches {
		if !slices.Contains(judged, p.Path) {
			in = append(in, loosen.Patch{File: p.Path, Patch: p.Patch})
		}
	}
	return loosen.Guarded(t.GuardPaths, in), nil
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
