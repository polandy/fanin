package gate

import "github.com/polandy/fanin/internal/forge"

// oldPaths lists the old paths of the renamed files, which the forge's file list leaves out (SCENARIOS QL-48).
func oldPaths(patches []forge.FilePatch) []string {
	var old []string
	for _, p := range patches {
		if p.From != "" {
			old = append(old, p.From)
		}
	}
	return old
}
