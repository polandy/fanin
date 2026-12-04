package gate

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/loosen"
	"github.com/polandy/fanin/internal/scope"
)

// GuardNeedsGo is the last reason of a RED whose cause is CauseOwner.
const GuardNeedsGo = "loosens a quality guard; it needs the owner's go for this PR"

// guard turns the green res into a RED with CauseOwner when the PR changes a guarded file and the diff loosens it.
// An unreadable file list or diff is an error wrapping ErrUnreadable, never a pass (SCENARIOS QL-6).
func guard(ctx context.Context, r Reader, t Target, res Result) (Result, error) {
	files, err := r.Files(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, fmt.Errorf("%w: files of %s#%d for the guard: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	if len(scope.Inside(t.GuardPaths, files)) == 0 {
		return res, nil
	}
	pr, ok := r.(forge.Patches)
	if !ok {
		return Result{}, fmt.Errorf("%w: the forge of %s cannot read PR diffs, which quality.guard_paths needs",
			ErrUnreadable, t.Repo)
	}
	patches, err := pr.Patches(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, fmt.Errorf("%w: diff of %s#%d for the guard: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	in := make([]loosen.Patch, 0, len(patches))
	for _, p := range patches {
		in = append(in, loosen.Patch{File: p.Path, Patch: p.Patch})
	}
	found := loosen.Guarded(t.GuardPaths, in)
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
