package gate

import (
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/loosen"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/scope"
)

// ownerOnlyPaths are the guarded files only the owner releases, whatever the project's list says (SCENARIOS QL-55).
var ownerOnlyPaths = slices.Concat(pathglob.WorkflowDirs, []string{"**/" + agentDir + "/"}, pathglob.CIGuardPaths,
	pathglob.VerifyScripts, scope.SecretLike)

// hold is what one guard setting has against a green PR; without reasons it does not hold it.
type hold struct {
	reasons []string
	// files are the guarded files the reasons name.
	files []string
	// ownerOnly says a guarded file of the PR is the owner's alone, so the second check may not clear any.
	ownerOnly bool
}

// join adds the findings of o after those of h.
func (h hold) join(o hold) hold {
	return hold{reasons: slices.Concat(h.reasons, o.reasons), files: slices.Concat(h.files, o.files),
		ownerOnly: h.ownerOnly || o.ownerOnly}
}

// result is res when h does not hold the PR or cleared is the head of a checkable one, else a RED with CauseOwner.
func (h hold) result(res Result, cleared string) Result {
	if len(h.reasons) == 0 || (!h.ownerOnly && cleared != "" && cleared == res.Head) {
		return res
	}
	out := red(CauseOwner, h.reasons...)
	out.Head = res.Head
	if h.ownerOnly {
		return out
	}
	out.Checkable = true
	for _, f := range h.files {
		if !slices.Contains(out.GuardFiles, f) {
			out.GuardFiles = append(out.GuardFiles, f)
		}
	}
	return out
}

// guardHold is the hold of the quality.guard_paths files the PR changed, those it moved away and its loosenings.
func guardHold(changed, gone []string, found []loosen.Finding, patches []forge.FilePatch) hold {
	h := hold{reasons: movedReasons(gone), ownerOnly: len(gone) > 0 || ownerOnlyKind(changed)}
	for _, f := range found {
		h.reasons = append(h.reasons, fmt.Sprintf("guarded file %s: %s: %s", f.File, f.Kind, f.Line))
		h.files = append(h.files, f.File)
		h.ownerOnly = h.ownerOnly || definite(f, patches)
	}
	if len(h.reasons) > 0 {
		h.reasons = append(h.reasons, GuardNeedsGo)
	}
	return h
}

// ownerOnlyKind reports whether one of the guarded files is of a kind only the owner releases.
func ownerOnlyKind(files []string) bool { return len(scope.Inside(ownerOnlyPaths, files)) > 0 }

// definite reports whether f is a loosening no second check may clear: every kind but an ambiguous change whose diff
// the forge gave.
func definite(f loosen.Finding, patches []forge.FilePatch) bool {
	if f.Kind != loosen.Ambiguous {
		return true
	}
	seen := false
	for _, p := range patches {
		if p.Path != f.File {
			continue
		}
		if p.Patch == "" {
			return true
		}
		seen = true
	}
	return !seen
}
