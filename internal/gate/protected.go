package gate

import (
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/loosen"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/scope"
)

// anyFile is the guard glob of a file that is already known to be guarded.
var anyFile = []string{"**"}

// ProtectedNeedGo is the last reason of a RED for a PR that changes a file of pathglob.OwnerGoPaths.
const ProtectedNeedGo = "changes a workflow or secret file; it needs the owner's go for this PR"

// protectedHold holds a PR that changes or moves away a workflow or secret file, whatever the project's config says
// (SCENARIOS QL-60).
func protectedHold(files, old []string) hold {
	matched := scope.Inside(pathglob.OwnerGoPaths, slices.Concat(files, old))
	if len(matched) == 0 {
		return hold{}
	}
	return hold{reasons: []string{"changes protected files: " + strings.Join(matched, ", "), ProtectedNeedGo},
		files: matched, ownerOnly: true}
}

// touched is files plus the paths only patches name, each once.
func touched(files []string, patches []forge.FilePatch) []string {
	out := slices.Clone(files)
	for _, p := range patches {
		if !slices.Contains(out, p.Path) {
			out = append(out, p.Path)
		}
	}
	return out
}

// guardedFiles returns the files on a guard glob of the project or on the fixed pathglob.LoosenCheckPaths, which leave
// out the feature maps (SCENARIOS QL-61).
func guardedFiles(guard, files []string) []string {
	return slices.DeleteFunc(slices.Clone(files), func(f string) bool {
		one := []string{f}
		return len(scope.Inside(guard, one)) == 0 &&
			(scope.IsFeatureMap(f) || len(scope.Inside(pathglob.LoosenCheckPaths, one)) == 0)
	})
}

// judged returns the loosenings of the guarded files among patches, except lists, which are judged by their content.
// A file whose diff cannot show what it holds now is ambiguous.
func judged(guard []string, patches []forge.FilePatch, lists []string) []loosen.Finding {
	var found []loosen.Finding
	for _, p := range patches {
		if slices.Contains(lists, p.Path) || len(guardedFiles(guard, []string{p.Path})) == 0 {
			continue
		}
		found = append(found, loosen.Guarded(anyFile, []loosen.Patch{{File: p.Path, Patch: p.Patch}})...)
		switch {
		case p.Patch == "":
		case p.Irregular:
			found = append(found, loosen.Finding{File: p.Path, Kind: loosen.Ambiguous,
				Line: "the file is or was no regular file"})
		case p.From != "":
			found = append(found, loosen.Finding{File: p.Path, Kind: loosen.Ambiguous, Line: "moved here from " + p.From})
		}
	}
	return found
}

// ProtectedNeedingGo names the files of a diff the gate holds for the owner in every project, each once: the fixed
// protected paths and ownerPathsFile, "" for none (SCENARIOS QL-63).
func ProtectedNeedingGo(patches []forge.FilePatch, ownerPathsFile string) []string {
	files, old := touched(nil, patches), oldPaths(patches)
	out := protectedHold(files, old).files
	if ownerPathsFile != "" && slices.Contains(slices.Concat(files, old), ownerPathsFile) {
		out = append(out, ownerPathsFile)
	}
	out = append(out, guardedFiles(nil, old)...)
	for _, f := range judged(nil, patches, nil) {
		if !slices.Contains(out, f.File) {
			out = append(out, f.File)
		}
	}
	return out
}
