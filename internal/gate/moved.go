package gate

import "github.com/polandy/fanin/internal/forge"

// oldPaths lists the old paths of the renamed files, which the forge's file list leaves out (SCENARIOS QL-51).
func oldPaths(patches []forge.FilePatch) []string {
	var old []string
	for _, p := range patches {
		if p.From != "" {
			old = append(old, p.From)
		}
	}
	return old
}

// movedReasons names each guarded file the PR moved away.
func movedReasons(gone []string) []string {
	var reasons []string
	for _, f := range gone {
		reasons = append(reasons, "guarded file "+f+": moved away")
	}
	return reasons
}
