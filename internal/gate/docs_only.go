package gate

import (
	"path"
	"strings"
)

// The docs-only rule's paths (see SCENARIOS GH-12).
const (
	docsDir   = "docs"
	docExt    = ".md"
	agentFile = "CLAUDE.md"
	agentDir  = ".claude"
)

// DocsOnly reports whether files is non-empty and every path is under docs/ or ends in .md, where any CLAUDE.md
// and anything under .claude/ count as code (see SCENARIOS GH-12).
func DocsOnly(files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		if path.Base(f) == agentFile || f == agentDir || strings.HasPrefix(f, agentDir+"/") ||
			strings.Contains(f, "/"+agentDir+"/") {
			return false
		}
		if !strings.HasPrefix(f, docsDir+"/") && !strings.HasSuffix(f, docExt) {
			return false
		}
	}
	return true
}
